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
	subtitleTrackSubRipSuffix       = "-srt"
	subtitleTrackTempExt            = ".tmp"
)

// Far above any real track; keeps a copy from eating the transcode directory's
// free space for HLS.
var subtitleTrackCacheMaxBytes int64 = 512 << 20

var removeSubtitleTrackCacheDir = os.RemoveAll

// subtitleTrackRead is what one read of the media file for a track's copy
// leaves a WebVTT request that waited on it, when no copy is there to convert.
// Reading the file again for the same packets could double a wait of minutes.
type subtitleTrackRead struct {
	// WebVTT is the conversion of a ref kept as WebVTT, kept or not.
	WebVTT []byte
	// Unkept is a Matroska copy not kept because FFmpeg logged an error
	// reading the file, read for a WebVTT request that was waiting for it.
	// UnkeptPath is where it would have been kept, and UnkeptGeneration the
	// generation of the file's copies it was made in.
	Unkept           []byte
	UnkeptPath       string
	UnkeptGeneration uint64
}

// subtitleTrackCopy is one track in one Matroska form, whatever version of its
// source, and subtitleTrackCutShort the copy last refused for it.
type subtitleTrackCopy struct {
	File            subtitleTrackFile
	StreamIndex     int64
	ConvertToSubRip bool
}

type subtitleTrackCutShort struct {
	CachePath string
	Size      int64
}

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
		form = subtitleTrackSubRipSuffix + subtitleTrackCacheExt
	}
	if ref.AsWebVTT {
		form = subtitleTrackWebVTTExt
	}
	source := scanner.FingerprintOf(info)
	name := fmt.Sprintf("%d-%d-%d-%d-%s-%s%s",
		ref.StreamIndex, source.Size, source.MtimeNS, source.CtimeNS, source.Device, source.Inode, form)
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
	// One critical section, so no invalidation and newer copy can come between
	// the admission and the removal of what this ref's name makes stale.
	app.SubtitleTrackCacheMu.Lock()
	_, admitted := app.admitSubtitleTrackRefLocked(ref, transcodeRoot)
	if admitted {
		removeStaleSubtitleTrackCopies(filepath.Dir(cachePath), ref.StreamIndex, filepath.Base(cachePath))
	}
	app.SubtitleTrackCacheMu.Unlock()
	if !admitted {
		return ""
	}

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

// Matroska copies and kept WebVTT are pruned apart: a track can have one of
// each, the first for its streams and the second for WebVTT requests.
func removeStaleSubtitleTrackCopies(dir string, streamIndex int64, keep string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	prefix := fmt.Sprintf("%d-", streamIndex)
	ext := filepath.Ext(keep)
	for _, entry := range entries {
		name := entry.Name()
		isCopyOfStream := strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ext)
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

// A WebVTT request copies here without the gate or a slot, since a viewer is
// waiting for its cues; a scheduled copy of the same track in the same form
// joins that read. What it returns answers the request without another read
// of the media file, as does the error a conversion to WebVTT ended with.
func (app *Application) copySubtitleTrack(ref subtitleTrackRef) (subtitleTrackRead, error) {
	transcodeRoot := app.hlsTranscodeRoot()
	if strings.TrimSpace(transcodeRoot) == "" {
		return subtitleTrackRead{}, nil
	}
	generation, admitted := app.admitSubtitleTrackRef(ref, transcodeRoot)
	if !admitted {
		return subtitleTrackRead{}, nil
	}
	// The copy is of the file the path leads to now, found once: that file names
	// the shared work and the copy and is the one FFmpeg is given, so a link
	// pointed at another file during the read cannot put that file's cues under
	// this one's name. A source that cannot be found starts no copy.
	sourcePath, err := filepath.EvalSymlinks(ref.SourcePath)
	if err != nil {
		return subtitleTrackRead{}, nil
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
		return subtitleTrackRead{}, nil
	}
	key := subtitleTrackCopyKey(ref, transcodeRoot, generation, source)
	shared, err, _ := app.SubtitleTrackCopyGroup.Do(key, func() (any, error) {
		return app.extractSubtitleTrackToCache(ref, transcodeRoot, generation, sourcePath, source)
	})
	read, _ := shared.(subtitleTrackRead)
	return read, err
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
// pruning go by ref's own path, as every other caller's do. Returns what the
// read leaves a WebVTT request waiting on it, or the error a conversion to
// WebVTT ended with.
func (app *Application) extractSubtitleTrackToCache(ref subtitleTrackRef, transcodeRoot string, generation uint64, sourcePath string, before fs.FileInfo) (subtitleTrackRead, error) {
	cached := app.cachedSubtitleTrack(ref)
	if cached != "" {
		return subtitleTrackRead{}, nil
	}
	freeBytes, err := freeDiskBytes(transcodeRoot)
	lowOnSpace := err == nil && freeBytes < hlsMinFreeTranscodeBytes
	if lowOnSpace {
		app.Logger.Warn("not caching subtitle track: transcode directory is nearly full",
			"track", ref.String(), "free_bytes", freeBytes)
		return subtitleTrackRead{}, nil
	}

	cachePath := subtitleTrackCachePath(transcodeRoot, ref, before)
	err = os.MkdirAll(filepath.Dir(cachePath), 0o755)
	if err != nil {
		app.Logger.Warn("could not create subtitle track cache directory", "track", ref.String(), "error", err)
		return subtitleTrackRead{}, nil
	}
	temp, err := os.CreateTemp(filepath.Dir(cachePath), fmt.Sprintf("%d-*%s", ref.StreamIndex, subtitleTrackTempExt))
	if err != nil {
		app.Logger.Warn("could not create subtitle track cache file", "track", ref.String(), "error", err)
		return subtitleTrackRead{}, nil
	}
	tempPath := temp.Name()
	_ = temp.Close()
	defer func() { _ = os.Remove(tempPath) }()

	ctx, cancel := context.WithTimeout(app.HLS.shutdownContext(), subtitleTrackExtractTimeout)
	defer cancel()
	startedAt := time.Now()
	var read subtitleTrackRead
	var diagnostics string
	if ref.AsWebVTT {
		read.WebVTT, diagnostics, err = app.FFmpeg.ExtractSubtitleAsWebVTT(ctx, sourcePath, ref.StreamIndex)
		if err != nil {
			shuttingDown := app.HLS.shuttingDown()
			if shuttingDown {
				return subtitleTrackRead{}, nil
			}
			return subtitleTrackRead{}, err
		}
		// A read FFmpeg complained about may have lost cues, and a kept file
		// would outlive whatever cut it short.
		if diagnostics != "" {
			app.Logger.Warn("not caching subtitle track: FFmpeg reported errors reading it",
				"track", ref.String(), "diagnostics", diagnostics)
			return read, nil
		}
		tooLarge := int64(len(read.WebVTT)) >= subtitleTrackCacheMaxBytes
		if tooLarge {
			app.Logger.Warn("not caching subtitle track: it is larger than the cache allows",
				"track", ref.String(), "max_bytes", subtitleTrackCacheMaxBytes)
			return read, nil
		}
		err = os.WriteFile(tempPath, read.WebVTT, 0o600)
	} else {
		diagnostics, err = app.FFmpeg.ExtractSubtitleMatroska(ctx, ffmpeg.SubtitleExtractParams{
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
		return read, nil
	}
	copied, err := os.Stat(tempPath)
	if err != nil {
		return read, nil
	}
	if copied.Size() >= subtitleTrackCacheMaxBytes {
		app.Logger.Warn("not caching subtitle track: it is larger than the cache allows",
			"track", ref.String(), "max_bytes", subtitleTrackCacheMaxBytes)
		return read, nil
	}
	// A source rewritten or replaced meanwhile, or a moved transcode directory,
	// leaves an unreachable copy.
	after, err := os.Stat(sourcePath)
	sourceUnchanged := err == nil && subtitleTrackCachePath(transcodeRoot, ref, after) == cachePath
	rootUnchanged := app.hlsTranscodeRoot() == transcodeRoot
	if !sourceUnchanged || !rootUnchanged {
		return read, nil
	}
	// The scanner's invalidation may have removed this directory, or be removing
	// it. Holding the lock across the rename makes an invalidation either stop it
	// or remove what it published.
	file := subtitleTrackFile{Kind: ref.Kind, FileID: ref.FileID}
	app.SubtitleTrackCacheMu.Lock()
	invalidated := max(app.SubtitleTrackCacheMovedAt, app.SubtitleTrackCacheInvalidatedAt[file]) != generation
	// A read FFmpeg complained about may have lost packets, and a kept copy
	// would outlive whatever cut the read short. Without a copy every stream
	// reads the file again, so such a read that gives as many bytes as the
	// longest before it is taken for one of a file damaged as it lies, whose
	// copy holds all there is.
	logged := !invalidated && diagnostics != ""
	repeats, gaveLess := false, false
	if logged {
		repeats, gaveLess = app.subtitleTrackReadRepeatsLocked(ref, cachePath, copied.Size())
	}
	cutShort := logged && !repeats
	publishes := !invalidated && !cutShort
	if publishes {
		err = os.Rename(tempPath, cachePath)
	}
	renamed := publishes && err == nil
	if renamed {
		delete(app.SubtitleTrackCacheCutShort, subtitleTrackCopyOf(ref))
	}
	// A read that gave less than one before is known to have lost cues: a
	// request waiting on it reads the media file instead.
	wanted := cutShort && !gaveLess && app.SubtitleTrackUnkeptWanted[subtitleTrackCopyOf(ref)] > 0
	app.SubtitleTrackCacheMu.Unlock()
	if cutShort {
		app.Logger.Warn("not caching subtitle track: FFmpeg reported errors reading it",
			"track", ref.String(), "diagnostics", diagnostics)
	}
	if wanted {
		unkept, readErr := os.ReadFile(tempPath)
		if readErr == nil {
			read.Unkept = unkept
			read.UnkeptPath = cachePath
			read.UnkeptGeneration = generation
		}
	}
	if cutShort {
		return read, nil
	}
	if invalidated {
		return read, nil
	}
	if err != nil {
		app.Logger.Warn("could not publish cached subtitle track", "track", ref.String(), "error", err)
		return read, nil
	}

	size := int64(0)
	published, statErr := os.Stat(cachePath)
	if statErr == nil {
		size = published.Size()
	}
	if diagnostics != "" {
		app.Logger.Warn("subtitle track cached from a read FFmpeg reported errors in: none before gave more, and one gave as much",
			"track", ref.String(), "diagnostics", diagnostics)
	}
	app.Logger.Info("subtitle track cached",
		"track", ref.String(),
		"bytes", size,
		"duration_ms", time.Since(startedAt).Milliseconds(),
	)
	return read, nil
}

// Reports whether a read of this track that FFmpeg complained about gave as
// many bytes as the longest such read of the same source, which the copy's name
// tells, or gave less, and remembers the longest. A read that gave less than
// one before was cut short by something that passes, and is not what a later
// one is compared with. One record a track: it goes when the copy is
// published, the file is invalidated or the cache is removed.
func (app *Application) subtitleTrackReadRepeatsLocked(ref subtitleTrackRef, cachePath string, size int64) (repeats, gaveLess bool) {
	if app.SubtitleTrackCacheCutShort == nil {
		app.SubtitleTrackCacheCutShort = make(map[subtitleTrackCopy]subtitleTrackCutShort)
	}
	copyOf := subtitleTrackCopyOf(ref)
	read := subtitleTrackCutShort{CachePath: cachePath, Size: size}
	longest := app.SubtitleTrackCacheCutShort[copyOf]
	gaveLess = longest.CachePath == cachePath && size < longest.Size
	if gaveLess {
		return false, true
	}
	app.SubtitleTrackCacheCutShort[copyOf] = read
	return longest == read, false
}

func subtitleTrackCopyOf(ref subtitleTrackRef) subtitleTrackCopy {
	return subtitleTrackCopy{
		File:            subtitleTrackFile{Kind: ref.Kind, FileID: ref.FileID},
		StreamIndex:     ref.StreamIndex,
		ConvertToSubRip: ref.ConvertToSubRip,
	}
}

// Counts, by delta, the WebVTT requests waiting on a copy of ref to convert
// it. A copy the read does not keep is read into memory only while one of them
// is there to take it: not for a stream, whose track may be a bitmap one of
// hundreds of MiB. A request that begins to wait once the read has ended is
// handed nothing, and reads the media file.
func (app *Application) wantUnkeptSubtitleTrack(ref subtitleTrackRef, delta int) {
	copyOf := subtitleTrackCopyOf(ref)
	app.SubtitleTrackCacheMu.Lock()
	defer app.SubtitleTrackCacheMu.Unlock()
	if app.SubtitleTrackUnkeptWanted == nil {
		app.SubtitleTrackUnkeptWanted = make(map[subtitleTrackCopy]int)
	}
	waiting := app.SubtitleTrackUnkeptWanted[copyOf] + delta
	if waiting <= 0 {
		delete(app.SubtitleTrackUnkeptWanted, copyOf)
		return
	}
	app.SubtitleTrackUnkeptWanted[copyOf] = waiting
}

// The copy read did not keep, when a lookup for ref made now would have found
// it had it been kept: ref is admitted as a lookup's is, in the generation the
// copy was made in, and the source and the transcode directory are still those
// it was made for. A link pointed at another file since, an invalidation or a
// transcode directory moved, even there and back, leaves nil, as the lookup
// would have missed, and the request reads the file its path leads to instead
// of converting one file's cues against another's start time.
func (app *Application) unkeptSubtitleTrackFor(ref subtitleTrackRef, read subtitleTrackRead) []byte {
	if read.Unkept == nil {
		return nil
	}
	transcodeRoot := app.hlsTranscodeRoot()
	generation, admitted := app.admitSubtitleTrackRef(ref, transcodeRoot)
	sameCopies := admitted && generation == read.UnkeptGeneration
	if !sameCopies {
		return nil
	}
	current, err := os.Stat(ref.SourcePath)
	stillTheSource := err == nil && subtitleTrackCachePath(transcodeRoot, ref, current) == read.UnkeptPath
	if !stillTheSource {
		return nil
	}
	return read.Unkept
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
	for copyOf := range app.SubtitleTrackCacheCutShort {
		ofFile := copyOf.File == subtitleTrackFile{Kind: kind, FileID: fileID}
		if ofFile {
			delete(app.SubtitleTrackCacheCutShort, copyOf)
		}
	}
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
	clear(app.SubtitleTrackCacheCutShort)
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
		isCopy := strings.HasSuffix(path, subtitleTrackCacheExt) || strings.HasSuffix(path, subtitleTrackWebVTTExt)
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
