//go:build externalbin

package ffmpeg

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"igloo/cmd/internal/ffmpeg/subtitletestutil"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/mediabin"
	"igloo/cmd/internal/must"
)

// segmentPayloadOffset is where a streamed Segment's children begin: the
// EBML header, then the Segment ID and its 8-byte unknown size. A player that
// reloads the stream from byte 0 rejects a Segment found at another offset.
func segmentPayloadOffset(t *testing.T, stream []byte) int {
	t.Helper()
	segmentAt := bytes.Index(stream, []byte{0x18, 0x53, 0x80, 0x67})
	if segmentAt < 0 {
		t.Fatalf("no Segment in stream %x", stream[:min(len(stream), 64)])
	}
	return segmentAt + 4 + 8
}

type subtitleStreamFixtureTrack struct {
	name    string
	path    string
	stream  int64
	convert bool
	// wantSource lists the packet times a stream from 0 must carry, in source
	// time; nil means the source's own packets of that stream.
	wantSource []float64
}

// TestExternalFFmpegSubtitleStreamsLandOnTheSessionTimeline pins, against the
// real FFmpeg, what the argument tests only describe: a streamed track carries
// exactly the source's packets at or after the session start, rebased by it,
// whether it is copied or converted, read from the media file or from its
// cached copy; and both inputs open with byte-identical headers.
func TestExternalFFmpegSubtitleStreamsLandOnTheSessionTimeline(t *testing.T) {
	ffmpegPath := externalFFmpegPath(t)
	ffprobePath, err := mediabin.ResolveExternal("ffprobe", "IGLOO_FFPROBE_PATH")
	must.NoErr(t, err, "resolve external ffprobe")
	workspace := t.TempDir()
	fixtures, err := subtitletestutil.BuildFixtures(ffmpegPath, workspace)
	must.NoErr(t, err, "build fixtures")
	f := &ffmpeg{bin: ffmpegPath}

	cueStarts := make([]float64, len(subtitletestutil.FixtureCues))
	for i, cue := range subtitletestutil.FixtureCues {
		cueStarts[i] = cue.Start
	}
	tracks := []subtitleStreamFixtureTrack{
		{name: "PGS copied", path: fixtures.Matroska, stream: subtitletestutil.MatroskaPGSStream},
		{name: "SubRip copied", path: fixtures.Matroska, stream: subtitletestutil.MatroskaSubRipStream},
		{name: "DVD copied", path: fixtures.Matroska, stream: subtitletestutil.MatroskaDVDStream},
		// The MP4 track pads its gaps with empty samples, which SubRip drops.
		{name: "mov_text converted", path: fixtures.MP4, stream: subtitletestutil.MP4MovTextStream, convert: true, wantSource: cueStarts},
		{name: "WebVTT converted", path: fixtures.Matroska, stream: subtitletestutil.MatroskaWebVTTStream, convert: true},
		{name: "source with a nonzero start", path: fixtures.ShiftedMatroska, stream: subtitletestutil.MatroskaSubRipStream},
	}

	for _, track := range tracks {
		t.Run(track.name, func(t *testing.T) {
			sourceTimes := track.wantSource
			if sourceTimes == nil {
				sourceTimes, err = subtitletestutil.PacketTimes(ffprobePath, track.path, int(track.stream))
				must.NoErr(t, err)
			}
			if len(sourceTimes) == 0 {
				t.Fatalf("fixture track has no packets")
			}

			cachePath := filepath.Join(t.TempDir(), "track.tmp")
			ctx, cancel := context.WithTimeout(context.Background(), externalFFmpegIntegrationTimeout)
			defer cancel()
			_, err = f.ExtractSubtitleMatroska(ctx, SubtitleExtractParams{
				SourcePath:      track.path,
				StreamIndex:     track.stream,
				ConvertToSubRip: track.convert,
				OutputPath:      cachePath,
			})
			must.NoErr(t, err, "ExtractSubtitleMatroska")
			cachedTimes, err := subtitletestutil.PacketTimes(ffprobePath, cachePath, 0)
			must.NoErr(t, err)
			requireTimes(t, "cached track", cachedTimes, sourceTimes)

			var firstHeader []byte
			for _, start := range []float64{0, 3.5, 6} {
				want := timesFrom(sourceTimes, start)

				fromSource := streamSubtitleForTest(t, f, SubtitleStreamParams{
					InputPath:       track.path,
					StreamIndex:     track.stream,
					ConvertToSubRip: track.convert,
					StartSec:        start,
				})
				fromCache := streamSubtitleForTest(t, f, SubtitleStreamParams{
					InputPath: cachePath,
					FromCache: true,
					StartSec:  start,
				})

				label := fmt.Sprintf("start %.1f", start)
				requireTimes(t, label+" from the source", streamPacketTimes(t, ffprobePath, fromSource), want)
				requireSameLanguage(t, ffprobePath, track.path, int(track.stream), fromSource)
				requireSameLanguage(t, ffprobePath, track.path, int(track.stream), fromCache)
				requireTimes(t, label+" from the cache", streamPacketTimes(t, ffprobePath, fromCache), want)

				sourceHeader := fromSource[:segmentPayloadOffset(t, fromSource)]
				cacheHeader := fromCache[:segmentPayloadOffset(t, fromCache)]
				if !bytes.Equal(sourceHeader, cacheHeader) {
					t.Fatalf("%s: source and cache streams open differently:\n%x\n%x", label, sourceHeader, cacheHeader)
				}
				if firstHeader == nil {
					firstHeader = sourceHeader
				}
				if !bytes.Equal(sourceHeader, firstHeader) {
					t.Fatalf("%s: stream opens differently from the start-0 stream", label)
				}

				primed, primeErr := helpers.ReadMatroskaHeader(bufio.NewReader(bytes.NewReader(fromSource)))
				if primeErr != nil {
					t.Fatalf("%s: FFmpeg's stream cannot be primed: %v", label, primeErr)
				}
				if !bytes.HasSuffix(primed, helpers.MatroskaPrimerCluster) {
					t.Fatalf("%s: primed header does not end with the primer", label)
				}
			}
		})
	}

	t.Run("primed stream with a keepalive still demuxes", func(t *testing.T) {
		raw := streamSubtitleForTest(t, f, SubtitleStreamParams{
			InputPath:   fixtures.Matroska,
			StreamIndex: subtitletestutil.MatroskaPGSStream,
			StartSec:    3.5,
		})
		src := bufio.NewReader(bytes.NewReader(raw))
		header, primeErr := helpers.ReadMatroskaHeader(src)
		must.NoErr(t, primeErr, "ReadMatroskaHeader")
		rest, readErr := io.ReadAll(src)
		must.NoErr(t, readErr, "read rest")
		// A Void between the primer and the first real Cluster, where the
		// relay writes one while FFmpeg reads ahead to a sparse track's cue.
		primed := bytes.Join([][]byte{header, {0xEC, 0x81, 0x00}, rest}, nil)
		want := timesFrom(mustPacketTimes(t, ffprobePath, fixtures.Matroska, subtitletestutil.MatroskaPGSStream), 3.5)
		requireTimes(t, "primed stream", streamPacketTimes(t, ffprobePath, primed), want)
	})

	t.Run("WebVTT from the cache matches WebVTT from the source", func(t *testing.T) {
		textTracks := []subtitleStreamFixtureTrack{
			{name: "SubRip", path: fixtures.Matroska, stream: subtitletestutil.MatroskaSubRipStream},
			{name: "mov_text", path: fixtures.MP4, stream: subtitletestutil.MP4MovTextStream, convert: true},
			// The media file's conversion subtracts its 2 s container start;
			// the copy keeps the raw timestamps, so its conversion is shifted.
			{name: "SubRip in a source with a nonzero start", path: fixtures.ShiftedMatroska, stream: subtitletestutil.MatroskaSubRipStream},
		}
		for _, track := range textTracks {
			sourceStart, startErr := subtitletestutil.ContainerStart(ffprobePath, track.path)
			must.NoErr(t, startErr)
			ctx, cancel := context.WithTimeout(context.Background(), externalFFmpegIntegrationTimeout)
			cachePath := filepath.Join(t.TempDir(), "track.tmp")
			_, extractErr := f.ExtractSubtitleMatroska(ctx, SubtitleExtractParams{
				SourcePath: track.path, StreamIndex: track.stream, ConvertToSubRip: track.convert, OutputPath: cachePath,
			})
			if extractErr != nil {
				cancel()
				t.Fatalf("%s: ExtractSubtitleMatroska: %v", track.name, extractErr)
			}
			fromSource, diagnostics, sourceErr := f.ExtractSubtitleAsWebVTT(ctx, track.path, track.stream)
			fromCache, cacheErr := f.ExtractCachedSubtitleAsWebVTT(ctx, cachePath, sourceStart)
			cancel()
			if sourceErr != nil || cacheErr != nil {
				t.Fatalf("%s: WebVTT from source: %v, from cache: %v", track.name, sourceErr, cacheErr)
			}
			if !bytes.Equal(fromSource, fromCache) {
				t.Fatalf("%s: WebVTT differs\nsource:\n%s\ncache:\n%s", track.name, fromSource, fromCache)
			}
			if !bytes.Contains(fromSource, []byte("-->")) {
				t.Fatalf("%s: no cues to compare:\n%s", track.name, fromSource)
			}
			if diagnostics != "" {
				t.Fatalf("%s: diagnostics for a whole file: %q", track.name, diagnostics)
			}
		}
	})

	// What keeps cut-short WebVTT out of the track cache: FFmpeg exits 0 with
	// the cues it reached, and says so only in its log.
	t.Run("a file that ends early converts with diagnostics", func(t *testing.T) {
		whole, readErr := os.ReadFile(fixtures.Matroska)
		must.NoErr(t, readErr, "read the fixture")
		truncated := filepath.Join(t.TempDir(), "truncated.mkv")
		must.NoErr(t, os.WriteFile(truncated, whole[:len(whole)*2/3], 0o600), "write the truncated file")
		ctx, cancel := context.WithTimeout(context.Background(), externalFFmpegIntegrationTimeout)
		defer cancel()

		fromWhole, _, wholeErr := f.ExtractSubtitleAsWebVTT(ctx, fixtures.Matroska, subtitletestutil.MatroskaWebVTTStream)
		must.NoErr(t, wholeErr, "convert the whole file")
		fromTruncated, diagnostics, err := f.ExtractSubtitleAsWebVTT(ctx, truncated, subtitletestutil.MatroskaWebVTTStream)

		must.NoErr(t, err, "convert the truncated file")
		cues := bytes.Count(fromTruncated, []byte("-->"))
		if cues == 0 || cues >= bytes.Count(fromWhole, []byte("-->")) {
			t.Fatalf("truncated file gave %d cues, want some but not all:\n%s", cues, fromTruncated)
		}
		if diagnostics == "" {
			t.Fatal("no diagnostics for a file that ends early")
		}
	})

	// What keeps a cut-short copy out of the track cache until it repeats: the
	// same diagnostics, and as many bytes from every read of a file that is
	// itself cut short.
	t.Run("a file that ends early copies with diagnostics and the same size each time", func(t *testing.T) {
		whole, readErr := os.ReadFile(fixtures.Matroska)
		must.NoErr(t, readErr, "read the fixture")
		truncated := filepath.Join(t.TempDir(), "truncated.mkv")
		must.NoErr(t, os.WriteFile(truncated, whole[:len(whole)*2/3], 0o600), "write the truncated file")
		ctx, cancel := context.WithTimeout(context.Background(), externalFFmpegIntegrationTimeout)
		defer cancel()
		copySize := func(sourcePath string) (int64, string) {
			outputPath := filepath.Join(t.TempDir(), "track.tmp")
			diagnostics, err := f.ExtractSubtitleMatroska(ctx, SubtitleExtractParams{
				SourcePath: sourcePath, StreamIndex: subtitletestutil.MatroskaWebVTTStream, OutputPath: outputPath,
			})
			must.NoErr(t, err, "ExtractSubtitleMatroska")
			info, err := os.Stat(outputPath)
			must.NoErr(t, err)
			return info.Size(), diagnostics
		}

		wholeSize, wholeDiagnostics := copySize(fixtures.Matroska)
		firstSize, firstDiagnostics := copySize(truncated)
		secondSize, _ := copySize(truncated)

		must.Eq(t, "diagnostics for a whole file", wholeDiagnostics, "")
		if firstDiagnostics == "" {
			t.Fatal("no diagnostics for a file that ends early")
		}
		sameAndLess := firstSize == secondSize && firstSize < wholeSize
		if !sameAndLess {
			t.Fatalf("copies of the truncated file are %d and %d bytes, of the whole file %d: want the same twice, and less",
				firstSize, secondSize, wholeSize)
		}
	})

	// A decoder complains on every read of a file whose video is damaged
	// while FFmpeg probes it, and the subtitle packets come through whole:
	// such a read is no cut-short one, or its copy would never be kept.
	t.Run("a damaged video stream converts and copies without diagnostics", func(t *testing.T) {
		// ffprobe writes the fields in its own order, so they are read by name.
		probe, probeErr := exec.Command(ffprobePath, "-v", "error", "-select_streams", "v:0",
			"-show_entries", "packet=pos,size", "-of", "default=noprint_wrappers=1", "-read_intervals", "%+#1", fixtures.Matroska).Output()
		must.NoErr(t, probeErr, "find the first video packet")
		packet := map[string]int{}
		for _, field := range strings.Fields(string(probe)) {
			name, value, _ := strings.Cut(field, "=")
			number, parseErr := strconv.Atoi(value)
			must.NoErr(t, parseErr, "packet "+name)
			packet[name] = number
		}
		pos, size := packet["pos"], packet["size"]
		if size == 0 {
			t.Fatalf("ffprobe gave no first video packet: %q", probe)
		}
		media, readErr := os.ReadFile(fixtures.Matroska)
		must.NoErr(t, readErr, "read the fixture")
		damagedAt := pos + size/2
		copy(media[damagedAt:damagedAt+24], bytes.Repeat([]byte{0xff}, 24))
		damaged := filepath.Join(t.TempDir(), "damaged video.mkv")
		must.NoErr(t, os.WriteFile(damaged, media, 0o600), "write the damaged file")
		ctx, cancel := context.WithTimeout(context.Background(), externalFFmpegIntegrationTimeout)
		defer cancel()
		var stderr bytes.Buffer
		check := exec.CommandContext(ctx, ffmpegPath, "-v", "error", "-i", damaged,
			"-map", fmt.Sprintf("0:%d", subtitletestutil.MatroskaWebVTTStream), "-c:s", "webvtt", "-f", "webvtt", "pipe:1")
		check.Stderr = &stderr
		must.NoErr(t, check.Run(), "read the damaged file")
		if !strings.Contains(stderr.String(), "[h264 @") {
			t.Fatalf("the decoder said nothing of the damage, so this proves nothing: %q", stderr.String())
		}

		fromWhole, _, wholeErr := f.ExtractSubtitleAsWebVTT(ctx, fixtures.Matroska, subtitletestutil.MatroskaWebVTTStream)
		must.NoErr(t, wholeErr, "convert the whole file")
		fromDamaged, diagnostics, err := f.ExtractSubtitleAsWebVTT(ctx, damaged, subtitletestutil.MatroskaWebVTTStream)
		must.NoErr(t, err, "convert the damaged file")
		must.Eq(t, "WebVTT of the damaged file", string(fromDamaged), string(fromWhole))
		must.Eq(t, "diagnostics converting it", diagnostics, "")
		copySize := func(sourcePath string) (int64, string) {
			copyPath := filepath.Join(t.TempDir(), "track.tmp")
			copyDiagnostics, copyErr := f.ExtractSubtitleMatroska(ctx, SubtitleExtractParams{
				SourcePath: sourcePath, StreamIndex: subtitletestutil.MatroskaWebVTTStream, OutputPath: copyPath,
			})
			must.NoErr(t, copyErr, "copy the track of "+sourcePath)
			info, statErr := os.Stat(copyPath)
			must.NoErr(t, statErr)
			return info.Size(), copyDiagnostics
		}
		wholeSize, _ := copySize(fixtures.Matroska)
		damagedSize, diagnostics := copySize(damaged)
		must.Eq(t, "diagnostics copying it", diagnostics, "")
		must.Eq(t, "bytes of its copy", damagedSize, wholeSize)
	})

	t.Run("a copy that reaches its size cap is reported by its size", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), externalFFmpegIntegrationTimeout)
		defer cancel()
		cachePath := filepath.Join(t.TempDir(), "track.tmp")
		const maxBytes = 512
		_, err := f.ExtractSubtitleMatroska(ctx, SubtitleExtractParams{
			SourcePath: fixtures.Matroska, StreamIndex: subtitletestutil.MatroskaPGSStream, OutputPath: cachePath, MaxBytes: maxBytes,
		})
		must.NoErr(t, err, "ExtractSubtitleMatroska")
		info, err := os.Stat(cachePath)
		must.NoErr(t, err)
		if info.Size() < maxBytes {
			t.Fatalf("capped copy is %d bytes, under its %d-byte cap: a cut copy would pass as complete", info.Size(), maxBytes)
		}
	})
}

func streamSubtitleForTest(t *testing.T, f *ffmpeg, params SubtitleStreamParams) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), externalFFmpegIntegrationTimeout)
	defer cancel()
	stream, err := f.StreamSubtitleMatroska(ctx, params)
	if err != nil {
		t.Fatalf("StreamSubtitleMatroska(%+v): %v", params, err)
	}
	out, readErr := io.ReadAll(stream)
	waitErr := stream.Wait()
	if readErr != nil || waitErr != nil {
		t.Fatalf("StreamSubtitleMatroska(%+v): read %v, wait %v", params, readErr, waitErr)
	}
	return out
}

func streamPacketTimes(t *testing.T, ffprobePath string, stream []byte) []float64 {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stream.mkv")
	err := os.WriteFile(path, stream, 0o644)
	must.NoErr(t, err, "write stream")
	return mustPacketTimes(t, ffprobePath, path, 0)
}

func mustPacketTimes(t *testing.T, ffprobePath string, path string, streamIndex int) []float64 {
	t.Helper()
	times, err := subtitletestutil.PacketTimes(ffprobePath, path, streamIndex)
	must.NoErr(t, err)
	return times
}

// requireSameLanguage checks that a streamed track keeps its language tag,
// which a player reads to label and pick it.
func requireSameLanguage(t *testing.T, ffprobePath string, sourcePath string, streamIndex int, stream []byte) {
	t.Helper()
	want, err := subtitletestutil.StreamLanguage(ffprobePath, sourcePath, streamIndex)
	must.NoErr(t, err)
	path := filepath.Join(t.TempDir(), "stream.mkv")
	err = os.WriteFile(path, stream, 0o644)
	must.NoErr(t, err)
	got, err := subtitletestutil.StreamLanguage(ffprobePath, path, 0)
	must.NoErr(t, err)
	if got != want {
		t.Fatalf("streamed track language = %q, want the source's %q", got, want)
	}
}

// timesFrom keeps the source times at or after start, rebased onto it.
func timesFrom(sourceTimes []float64, start float64) []float64 {
	var out []float64
	for _, value := range sourceTimes {
		atOrAfter := value >= start-0.0005
		if atOrAfter {
			out = append(out, value-start)
		}
	}
	return out
}

func requireTimes(t *testing.T, label string, got []float64, want []float64) {
	t.Helper()
	matches := len(got) == len(want)
	for i := 0; matches && i < len(got); i++ {
		matches = math.Abs(got[i]-want[i]) <= 0.001
	}
	if !matches {
		t.Fatalf("%s: packet times %v, want %v", label, got, want)
	}
}
