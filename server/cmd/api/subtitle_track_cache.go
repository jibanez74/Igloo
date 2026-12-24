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
	"igloo/cmd/internal/scanner"
)

// Keeps a single-track Matroska copy of each streamed subtitle track (a seek
// reloads the stream from its start). Named by stream index and by the source's
// size, mtime, ctime, device and inode, so a changed source simply misses, and
// by the codec plan, so a copy a request made with the plan of the file's rows
// before a rescan is not served. A track no Matroska copy converts to the same
// WebVTT has that WebVTT kept instead, beside the copy a stream makes.
const (
	subtitleTrackCacheDirName       = "igloo-subtitle-cache"
	subtitleTrackCacheRetention     = 30 * 24 * time.Hour
	subtitleTrackCacheSweepInterval = 24 * time.Hour
	subtitleTrackExtractTimeout     = 3 * time.Hour
	subtitleTrackCacheExt           = ".mkv"
	subtitleTrackWebVTTExt          = ".vtt"
	// Raise it when Igloo's FFmpeg writes WebVTT or SubRip another way, so that
	// what the build before converted is converted again.
	subtitleTrackConversionRevision = "-r4"
	subtitleTrackSubRipSuffix       = "-srt"
	subtitleTrackCutShortExt        = ".cut"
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
	// The copy is the track's WebVTT, not Matroska; never with ConvertToSubRip.
	AsWebVTT bool
	// The track cache's sequence, read before the file's rows were.
	ResolvedAt uint64
}

type subtitleTrackFile struct {
	Kind   mediaKind
	FileID int64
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

// The name holds what the scanner compares to tell a replaced file. A source
// replaced keeping its size and mtime therefore misses the old copy even when
// the invalidation's removal failed, or never ran in this cache directory, or a
// restart forgot it.
func subtitleTrackCachePath(transcodeRoot string, ref subtitleTrackRef, info fs.FileInfo) string {
	form := subtitleTrackCacheExt
	if ref.ConvertToSubRip {
		form = subtitleTrackSubRipSuffix + subtitleTrackConversionRevision + subtitleTrackCacheExt
	}
	if ref.AsWebVTT {
		form = subtitleTrackConversionRevision + subtitleTrackWebVTTExt
	}
	source := scanner.FingerprintOf(info)
	name := fmt.Sprintf("%d-%d-%d-%d-%s-%s%s",
		ref.StreamIndex, source.Size, source.MtimeNS, source.CtimeNS, source.Device, source.Inode, form)
	return filepath.Join(subtitleTrackCacheDir(transcodeRoot, ref.Kind, ref.FileID), name)
}

func (app *Application) cachedSubtitleTrack(ref subtitleTrackRef) string {
	return app.subtitleTrackCopyOnDisk(ref, false)
}

// The kept copy of ref's track or, when there is none, the longest Matroska
// copy that was not kept because FFmpeg logged an error reading the file. That
// one lies beside where the kept one would, under its name with
// subtitleTrackCutShortExt added, so it is found and missed as the kept one
// is. A WebVTT request converts it when the read it waited on kept
// none; no stream is served from it, so the next one reads the file again.
func (app *Application) convertibleSubtitleTrack(ref subtitleTrackRef) string {
	return app.subtitleTrackCopyOnDisk(ref, true)
}

func (app *Application) subtitleTrackCopyOnDisk(ref subtitleTrackRef, orCutShort bool) string {
	transcodeRoot := app.hlsTranscodeRoot()
	if strings.TrimSpace(transcodeRoot) == "" {
		return ""
	}
	lookedAt := time.Now()
	info, err := os.Stat(ref.SourcePath)
	if err != nil {
		return ""
	}
	keptPath := subtitleTrackCachePath(transcodeRoot, ref, info)
	cutShortPath := keptPath + subtitleTrackCutShortExt
	// One critical section, so no invalidation and newer copy can come between
	// the admission and the removal of what this ref's name makes stale, and
	// none is kept, and the one set aside removed, between the two looked for.
	// The copy found is marked used in it too, as a lookup for another version
	// of the source prunes a copy set aside by that time.
	found := ""
	app.SubtitleTrackCacheMu.Lock()
	_, admitted := app.admitSubtitleTrackRefLocked(ref, transcodeRoot)
	if admitted {
		removeStaleSubtitleTrackCopies(filepath.Dir(keptPath), ref.StreamIndex, filepath.Base(keptPath), lookedAt)
		found = subtitleTrackCopyAt(keptPath)
		if found == "" && orCutShort {
			found = subtitleTrackCopyAt(cutShortPath)
		}
	}
	if found != "" {
		now := time.Now()
		err = os.Chtimes(found, now, now)
		if err != nil {
			app.Logger.Warn("could not mark cached subtitle track used", "track", ref.String(), "error", err)
		}
	}
	app.SubtitleTrackCacheMu.Unlock()
	return found
}

// path when a copy is there, and "" otherwise.
func subtitleTrackCopyAt(path string) string {
	copied, err := os.Stat(path)
	if err != nil {
		return ""
	}
	if copied.Size() == 0 || !copied.Mode().IsRegular() {
		return ""
	}
	return path
}

// A copy set aside since then, or just before it, is left: keep is named from
// a stat of the source taken at lookedAt, so a source replaced since and a
// copy set aside for the new one would read as stale, and pruning it would drop
// the length a later read of that file is measured against. File times may
// trail the clock, hence the margin.
const subtitleTrackSetAsideMargin = time.Minute

// Matroska copies and kept WebVTT are pruned apart: a track can have one of
// each, the first for its streams and the other for WebVTT requests. A copy set
// aside goes with the Matroska copies, unless it is newer than the lookup.
func removeStaleSubtitleTrackCopies(dir string, streamIndex int64, keep string, lookedAt time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	prefix := fmt.Sprintf("%d-", streamIndex)
	ext := filepath.Ext(keep)
	setAsideExt := ext + subtitleTrackCutShortExt
	for _, entry := range entries {
		name := entry.Name()
		ofStream := strings.HasPrefix(name, prefix)
		isCopy := ofStream && strings.HasSuffix(name, ext)
		if isCopy && name != keep {
			_ = os.Remove(filepath.Join(dir, name))
		}
		isSetAside := ofStream && strings.HasSuffix(name, setAsideExt) && name != keep+subtitleTrackCutShortExt
		if !isSetAside {
			continue
		}
		info, err := entry.Info()
		setAsideBefore := err == nil && info.ModTime().Before(lookedAt.Add(-subtitleTrackSetAsideMargin))
		if setAsideBefore {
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
	transcodeRoot := app.hlsTranscodeRoot()
	generation, admitted := app.admitSubtitleTrackRef(ref, transcodeRoot)
	if !admitted {
		return
	}
	// One scheduled copy of a track holds a slot, whatever version of the source
	// each stream found; the copy itself is shared by version.
	key := subtitleTrackCopyKey(ref, transcodeRoot, generation, nil)
	_, _, _ = app.SubtitleTrackCacheGroup.Do(key, func() (any, error) {
		release, ok := app.acquireSubtitleTrackExtractSlot(ref)
		if !ok {
			return nil, nil
		}
		defer release()

		_, _ = app.copySubtitleTrack(ref)
		return nil, nil
	})
}

// WebVTT a copy for a ref kept as WebVTT converted. cutShort marks one from a
// read FFmpeg logged an error in, which may be missing cues.
type subtitleTrackWebVTT struct {
	cues     []byte
	cutShort bool
}

// A WebVTT request copies here without the gate or a slot, since a viewer is
// waiting for its cues; a scheduled copy of the same track in the same form
// joins that read. For a ref kept as WebVTT it returns the WebVTT converted,
// whether or not that could be kept, or the conversion's error: either answers
// the request without another read of the media file.
func (app *Application) copySubtitleTrack(ref subtitleTrackRef) (subtitleTrackWebVTT, error) {
	transcodeRoot := app.hlsTranscodeRoot()
	if strings.TrimSpace(transcodeRoot) == "" {
		return subtitleTrackWebVTT{}, nil
	}
	generation, admitted := app.admitSubtitleTrackRef(ref, transcodeRoot)
	if !admitted {
		return subtitleTrackWebVTT{}, nil
	}
	// The copy is of the file the path leads to now, found once: that file names
	// the shared work and the copy and is the one FFmpeg is given, so a link
	// pointed at another file during the read cannot put that file's cues under
	// this one's name. A source that cannot be found starts no copy.
	sourcePath, err := filepath.EvalSymlinks(ref.SourcePath)
	if err != nil {
		return subtitleTrackWebVTT{}, nil
	}
	isRelative := !filepath.IsAbs(sourcePath)
	if isRelative {
		// Still relative to the directory the process is in, which $PWD may not
		// name. The prefix keeps FFmpeg from reading a name such as file:x.mkv
		// as a protocol and a path.
		sourcePath = "." + string(filepath.Separator) + sourcePath
	}
	source, err := os.Stat(sourcePath)
	if err != nil {
		return subtitleTrackWebVTT{}, nil
	}
	key := subtitleTrackCopyKey(ref, transcodeRoot, generation, source)
	converted, err, _ := app.SubtitleTrackCopyGroup.Do(key, func() (any, error) {
		return app.extractSubtitleTrackToCache(ref, transcodeRoot, generation, sourcePath, source)
	})
	vtt, _ := converted.(subtitleTrackWebVTT)
	return vtt, err
}

// Callers share work on a copy only under the same key. It holds the path and
// plan a request resolved, so one that read the file's rows before a rescan
// shares nothing, and the directory and its generation, so no caller waits on a
// copy an invalidation or a moved cache already refused. It holds the source's
// identity too: a request for a file replaced while a copy of it is made must
// not be answered with the cues of the file before it. source is nil where the
// version does not matter, or the file cannot be found.
func subtitleTrackCopyKey(ref subtitleTrackRef, transcodeRoot string, generation uint64, source fs.FileInfo) string {
	copyOf := subtitleTrackCacheDir(transcodeRoot, ref.Kind, ref.FileID)
	if source != nil {
		copyOf = subtitleTrackCachePath(transcodeRoot, ref, source)
	}
	return fmt.Sprintf("%s:%d:%t:%t:g%d:%s", copyOf, ref.StreamIndex, ref.ConvertToSubRip, ref.AsWebVTT, generation, ref.SourcePath)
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
// sourcePath is ref's path with its links resolved, which FFmpeg reads, and
// before is that file as the caller found it, which names the copy; lookups and
// pruning go by ref's own path, as every other caller's do. Returns the WebVTT
// it converted for a ref kept as WebVTT, even when that was not published, or
// the error that conversion ended with.
func (app *Application) extractSubtitleTrackToCache(ref subtitleTrackRef, transcodeRoot string, generation uint64, sourcePath string, before fs.FileInfo) (subtitleTrackWebVTT, error) {
	cached := app.cachedSubtitleTrack(ref)
	if cached != "" {
		return subtitleTrackWebVTT{}, nil
	}
	freeBytes, err := freeDiskBytes(transcodeRoot)
	lowOnSpace := err == nil && freeBytes < hlsMinFreeTranscodeBytes
	if lowOnSpace {
		app.Logger.Warn("not caching subtitle track: transcode directory is nearly full",
			"track", ref.String(), "free_bytes", freeBytes)
		return subtitleTrackWebVTT{}, nil
	}

	cachePath := subtitleTrackCachePath(transcodeRoot, ref, before)
	err = os.MkdirAll(filepath.Dir(cachePath), 0o755)
	if err != nil {
		app.Logger.Warn("could not create subtitle track cache directory", "track", ref.String(), "error", err)
		return subtitleTrackWebVTT{}, nil
	}
	temp, err := os.CreateTemp(filepath.Dir(cachePath), fmt.Sprintf("%d-*%s", ref.StreamIndex, subtitleTrackTempExt))
	if err != nil {
		app.Logger.Warn("could not create subtitle track cache file", "track", ref.String(), "error", err)
		return subtitleTrackWebVTT{}, nil
	}
	tempPath := temp.Name()
	_ = temp.Close()
	defer func() { _ = os.Remove(tempPath) }()

	ctx, cancel := context.WithTimeout(app.HLS.shutdownContext(), subtitleTrackExtractTimeout)
	defer cancel()
	startedAt := time.Now()
	var vtt []byte
	// What FFmpeg logged copying the track, in a run that ended well.
	var copyDiagnostics string
	if ref.AsWebVTT {
		var diagnostics string
		vtt, diagnostics, err = app.FFmpeg.ExtractSubtitleAsWebVTT(ctx, sourcePath, ref.StreamIndex)
		if err != nil {
			shuttingDown := app.HLS.shuttingDown()
			if shuttingDown {
				return subtitleTrackWebVTT{}, nil
			}
			return subtitleTrackWebVTT{}, err
		}
		// A read FFmpeg complained about may have lost cues, and a kept file
		// would outlive whatever cut it short.
		if diagnostics != "" {
			app.Logger.Warn("not caching subtitle track: FFmpeg reported errors reading it",
				"track", ref.String(), "diagnostics", diagnostics)
			return subtitleTrackWebVTT{cues: vtt, cutShort: true}, nil
		}
		tooLarge := int64(len(vtt)) >= subtitleTrackCacheMaxBytes
		if tooLarge {
			app.Logger.Warn("not caching subtitle track: it is larger than the cache allows",
				"track", ref.String(), "max_bytes", subtitleTrackCacheMaxBytes)
			return subtitleTrackWebVTT{cues: vtt}, nil
		}
		err = os.WriteFile(tempPath, vtt, 0o600)
	} else {
		copyDiagnostics, err = app.FFmpeg.ExtractSubtitleMatroska(ctx, ffmpeg.SubtitleExtractParams{
			SourcePath:      sourcePath,
			StreamIndex:     ref.StreamIndex,
			ConvertToSubRip: ref.ConvertToSubRip,
			OutputPath:      tempPath,
			MaxBytes:        subtitleTrackCacheMaxBytes,
		})
	}
	if err != nil {
		shuttingDown := app.HLS.shuttingDown()
		if !shuttingDown {
			app.Logger.Warn("subtitle track cache extraction failed", "track", ref.String(), "error", err)
		}
		return subtitleTrackWebVTT{cues: vtt}, nil
	}
	copied, err := os.Stat(tempPath)
	if err != nil {
		return subtitleTrackWebVTT{cues: vtt}, nil
	}
	if copied.Size() >= subtitleTrackCacheMaxBytes {
		app.Logger.Warn("not caching subtitle track: it is larger than the cache allows",
			"track", ref.String(), "max_bytes", subtitleTrackCacheMaxBytes)
		return subtitleTrackWebVTT{cues: vtt}, nil
	}

	// A source rewritten or replaced meanwhile, or a moved transcode directory,
	// leaves an unreachable copy.
	after, err := os.Stat(sourcePath)
	sourceUnchanged := err == nil && subtitleTrackCachePath(transcodeRoot, ref, after) == cachePath
	rootUnchanged := app.hlsTranscodeRoot() == transcodeRoot
	if !sourceUnchanged || !rootUnchanged {
		return subtitleTrackWebVTT{cues: vtt}, nil
	}
	// The scanner's invalidation may have removed this directory, or be removing
	// it. Holding the lock across the rename makes an invalidation either stop it
	// or remove what it published.
	file := subtitleTrackFile{Kind: ref.Kind, FileID: ref.FileID}
	cutShortPath := cachePath + subtitleTrackCutShortExt
	app.SubtitleTrackCacheMu.Lock()
	invalidated := max(app.SubtitleTrackCacheMovedAt, app.SubtitleTrackCacheInvalidatedAt[file]) != generation
	// A read FFmpeg complained about may have lost packets, and a kept copy
	// would outlive whatever cut the read short, so its copy is set aside, the
	// longest of them, for WebVTT requests alone. Without a kept copy every
	// stream reads the file again, so such a read that gives as many bytes as
	// the longest before it is taken for one of a file damaged as it lies,
	// whose copy holds all there is. One that gives less lost cues the file
	// can give, and is dropped.
	logged := !invalidated && copyDiagnostics != ""
	longestCutShort := int64(-1)
	if logged {
		longest, statErr := os.Stat(cutShortPath)
		if statErr == nil {
			longestCutShort = longest.Size()
		}
	}
	cutShort := logged && copied.Size() != longestCutShort
	setAside := cutShort && copied.Size() > longestCutShort
	publishes := !invalidated && !cutShort
	if publishes {
		err = os.Rename(tempPath, cachePath)
	}
	if setAside {
		// Renaming keeps the time of FFmpeg's last write, which may be long
		// before now; a lookup prunes by when a copy was set aside.
		now := time.Now()
		datingErr := os.Chtimes(tempPath, now, now)
		if datingErr != nil {
			app.Logger.Warn("could not date the subtitle track copy set aside", "track", ref.String(), "error", datingErr)
		}
		err = os.Rename(tempPath, cutShortPath)
	}
	kept := publishes && err == nil
	if kept {
		_ = os.Remove(cutShortPath)
	}
	app.SubtitleTrackCacheMu.Unlock()
	if invalidated {
		return subtitleTrackWebVTT{cues: vtt}, nil
	}
	if err != nil {
		app.Logger.Warn("could not publish cached subtitle track", "track", ref.String(), "error", err)
		return subtitleTrackWebVTT{cues: vtt}, nil
	}
	if cutShort {
		app.Logger.Warn("not caching subtitle track: FFmpeg reported errors reading it",
			"track", ref.String(), "diagnostics", copyDiagnostics,
			"bytes", copied.Size(), "longest_such_bytes", max(copied.Size(), longestCutShort))
		return subtitleTrackWebVTT{cues: vtt}, nil
	}
	if logged {
		app.Logger.Warn("subtitle track cached from a read FFmpeg reported errors in: none before gave more, and one gave as much",
			"track", ref.String(), "diagnostics", copyDiagnostics)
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
	return subtitleTrackWebVTT{cues: vtt}, nil
}

// Read before a file's rows are, so an invalidation committed meanwhile marks
// the ref built from them.
func (app *Application) subtitleTrackCacheSnapshot() uint64 {
	app.SubtitleTrackCacheMu.Lock()
	defer app.SubtitleTrackCacheMu.Unlock()
	return app.SubtitleTrackCacheSequence
}

// Returns the generation of the file's copies, which changes when they are
// invalidated or the whole cache is, and whether ref may find or make one.
// Another file's invalidation changes neither: a scan commits many, and each
// would otherwise cost every copy in progress its read of a whole media file.
// A ref whose rows were read before the file's invalidation may not: it can
// name the path, stream or plan of the file the scanner replaced. Nor may any
// ref while a removal of the file's directory or of the cache it is in runs:
// that would serve what is being removed, or delete a new copy.
func (app *Application) admitSubtitleTrackRef(ref subtitleTrackRef, transcodeRoot string) (uint64, bool) {
	app.SubtitleTrackCacheMu.Lock()
	defer app.SubtitleTrackCacheMu.Unlock()
	return app.admitSubtitleTrackRefLocked(ref, transcodeRoot)
}

func (app *Application) admitSubtitleTrackRefLocked(ref subtitleTrackRef, transcodeRoot string) (uint64, bool) {
	file := subtitleTrackFile{Kind: ref.Kind, FileID: ref.FileID}
	dir := subtitleTrackCacheDir(transcodeRoot, ref.Kind, ref.FileID)
	root := subtitleTrackCacheRoot(transcodeRoot)
	invalidatedAt := app.SubtitleTrackCacheInvalidatedAt[file]
	generation := max(app.SubtitleTrackCacheMovedAt, invalidatedAt)
	resolvedBefore := ref.ResolvedAt < invalidatedAt
	removing := app.SubtitleTrackCacheRemoving[dir] > 0 || app.SubtitleTrackCacheRemoving[root] > 0
	return generation, !resolvedBefore && !removing
}

// Also stops copies in progress from being published (they may have read the old
// file), and requests that read the file's rows before it from finding or making
// one. Deletion runs off the caller's goroutine because the scanner calls this
// holding its lock; until it is done copies are neither served nor made, so
// nothing is served from, or published into, a directory being removed.
func (app *Application) invalidateSubtitleTrackCache(kind mediaKind, fileID int64) {
	transcodeRoot := app.hlsTranscodeRoot()
	hasCache := strings.TrimSpace(transcodeRoot) != ""
	dir := subtitleTrackCacheDir(transcodeRoot, kind, fileID)
	app.SubtitleTrackCacheMu.Lock()
	app.SubtitleTrackCacheSequence++
	if app.SubtitleTrackCacheInvalidatedAt == nil {
		app.SubtitleTrackCacheInvalidatedAt = make(map[subtitleTrackFile]uint64)
	}
	app.SubtitleTrackCacheInvalidatedAt[subtitleTrackFile{Kind: kind, FileID: fileID}] = app.SubtitleTrackCacheSequence
	if !hasCache {
		app.SubtitleTrackCacheMu.Unlock()
		return
	}
	app.countSubtitleTrackCacheRemovalLocked(dir)
	app.SubtitleTrackCacheMu.Unlock()

	app.removeCountedSubtitleTrackCachePath(dir)
}

// Also stops every copy being made from being published. Until the removal is
// done the old cache admits nothing, should the directory be set again.
func (app *Application) removeSubtitleTrackCacheRoot(transcodeRoot string) {
	if strings.TrimSpace(transcodeRoot) == "" {
		return
	}
	root := subtitleTrackCacheRoot(transcodeRoot)
	app.SubtitleTrackCacheMu.Lock()
	app.SubtitleTrackCacheSequence++
	app.SubtitleTrackCacheMovedAt = app.SubtitleTrackCacheSequence
	app.countSubtitleTrackCacheRemovalLocked(root)
	app.SubtitleTrackCacheMu.Unlock()

	app.removeCountedSubtitleTrackCachePath(root)
}

func (app *Application) countSubtitleTrackCacheRemovalLocked(path string) {
	if app.SubtitleTrackCacheRemoving == nil {
		app.SubtitleTrackCacheRemoving = make(map[string]int)
	}
	app.SubtitleTrackCacheRemoving[path]++
}

func (app *Application) removeCountedSubtitleTrackCachePath(path string) {
	app.Wait.Go(func() {
		err := removeSubtitleTrackCacheDir(path)
		if err != nil {
			app.Logger.Warn("could not remove cached subtitle tracks", "path", path, "error", err)
		}
		app.SubtitleTrackCacheMu.Lock()
		app.SubtitleTrackCacheRemoving[path]--
		if app.SubtitleTrackCacheRemoving[path] == 0 {
			delete(app.SubtitleTrackCacheRemoving, path)
		}
		app.SubtitleTrackCacheMu.Unlock()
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
		isCopy := strings.HasSuffix(path, subtitleTrackCacheExt) || strings.HasSuffix(path, subtitleTrackWebVTTExt) ||
			strings.HasSuffix(path, subtitleTrackCutShortExt)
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
