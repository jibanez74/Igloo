//go:build externalbin

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/ffmpeg/subtitletestutil"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/mediabin"
	"igloo/cmd/internal/must"
)

// TestSubtitleStream_RealFFmpegEndToEnd drives the routes over HTTP with the
// real FFmpeg: the primed stream carries the source's packets on the session
// timeline, the cached copy serves the same packets, and WebVTT read from the
// cache matches WebVTT read from the media file.
func TestSubtitleStream_RealFFmpegEndToEnd(t *testing.T) {
	overrideSubtitleStreamTiming(t, time.Hour, time.Second, time.Hour)
	realFFmpeg, err := ffmpeg.New()
	must.NoErr(t, err, "ffmpeg.New")
	ffmpegPath, err := mediabin.ResolveExternal("ffmpeg", "IGLOO_FFMPEG_PATH")
	must.NoErr(t, err, "resolve FFmpeg")
	ffprobePath, err := mediabin.ResolveExternal("ffprobe", "IGLOO_FFPROBE_PATH")
	must.NoErr(t, err, "resolve ffprobe")
	fixtures, err := subtitletestutil.BuildFixtures(ffmpegPath, t.TempDir())
	must.NoErr(t, err, "build fixtures")

	realFfprobe, err := ffprobe.New()
	must.NoErr(t, err, "ffprobe.New")

	app := setupTestApp(t)
	app.FFmpeg = realFFmpeg
	app.Ffprobe = realFfprobe
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	matroskaID := insertTestHLSMovieFixtureAt(t, app, "h264", 180, fixtures.Matroska, "mkv")
	insertTestSubtitle(t, app, matroskaID, subtitletestutil.MatroskaPGSStream, "hdmv_pgs_subtitle", "eng")
	insertTestSubtitle(t, app, matroskaID, subtitletestutil.MatroskaSubRipStream, "subrip", "spa")
	insertTestSubtitle(t, app, matroskaID, subtitletestutil.MatroskaDVDStream, "dvd_subtitle", "eng")
	insertTestSubtitle(t, app, matroskaID, subtitletestutil.MatroskaWebVTTStream, "webvtt", "ita")
	mp4ID := insertTestHLSMovieFixtureAt(t, app, "h264", 180, fixtures.MP4, "mp4")
	insertTestSubtitle(t, app, mp4ID, subtitletestutil.MP4MovTextStream, "mov_text", "eng")
	shiftedID := insertTestHLSMovieFixtureAt(t, app, "h264", 180, fixtures.ShiftedMatroska, "mkv")
	insertTestSubtitle(t, app, shiftedID, subtitletestutil.MatroskaSubRipStream, "subrip", "spa")
	insertTestSubtitle(t, app, shiftedID, subtitletestutil.MatroskaWebVTTStream, "webvtt", "ita")
	server := subtitleStreamServer(t, app, viewer.ID)

	get := func(t *testing.T, path string) []byte {
		t.Helper()
		response, getErr := http.Get(server.URL + path)
		if getErr != nil {
			t.Fatalf("GET %s: %v", path, getErr)
		}
		defer response.Body.Close()
		body, readErr := io.ReadAll(response.Body)
		if readErr != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d, read error %v, %d bytes", path, response.StatusCode, readErr, len(body))
		}
		return body
	}
	packetTimes := func(t *testing.T, stream []byte) []float64 {
		t.Helper()
		path := filepath.Join(t.TempDir(), "stream.mkv")
		writeErr := os.WriteFile(path, stream, 0o644)
		must.NoErr(t, writeErr)
		times, probeErr := subtitletestutil.PacketTimes(ffprobePath, path, 0)
		must.NoErr(t, probeErr)
		return times
	}
	requirePrimedAfterTracks := func(t *testing.T, stream []byte) {
		t.Helper()
		header, primeErr := helpers.ReadMatroskaHeader(bufio.NewReader(bytes.NewReader(stream)))
		must.NoErr(t, primeErr, "served stream does not parse")
		// ReadMatroskaHeader stops at Tracks and appends the primer, so a
		// stream primed by the server starts with exactly what it returns.
		if !bytes.HasPrefix(stream, header) {
			t.Fatal("the served stream does not carry the primer right after Tracks")
		}
	}

	tracks := []struct {
		name       string
		movieID    int64
		trackIndex string
		ref        subtitleTrackRef
		want       []float64
	}{
		{
			name: "PGS", movieID: matroskaID, trackIndex: "0",
			ref: subtitleTrackRef{Kind: mediaKindMovie, FileID: matroskaID, StreamIndex: subtitletestutil.MatroskaPGSStream, SourcePath: fixtures.Matroska},
			// Show and clear display sets at or after 3.5 s: the straddling
			// cue's clear, then both sets of the last two cues.
			want: []float64{1.0, 2.5, 3.5, 4.5, 6.0},
		},
		{
			name: "DVD", movieID: matroskaID, trackIndex: "2",
			ref:  subtitleTrackRef{Kind: mediaKindMovie, FileID: matroskaID, StreamIndex: subtitletestutil.MatroskaDVDStream, SourcePath: fixtures.Matroska},
			want: []float64{2.5, 4.5},
		},
		{
			name: "mov_text", movieID: mp4ID, trackIndex: "0",
			ref:  subtitleTrackRef{Kind: mediaKindMovie, FileID: mp4ID, StreamIndex: subtitletestutil.MP4MovTextStream, SourcePath: fixtures.MP4, ConvertToSubRip: true},
			want: []float64{2.5, 4.5},
		},
	}
	for _, track := range tracks {
		t.Run(track.name, func(t *testing.T) {
			path := movieSubtitleStreamPath(track.movieID, track.trackIndex, "?start=3.5")
			fromSource := get(t, path)
			requirePrimedAfterTracks(t, fromSource)
			requireTimesNear(t, "from the media file", packetTimes(t, fromSource), track.want)

			app.cacheSubtitleTrack(track.ref)
			if app.cachedSubtitleTrack(track.ref) == "" {
				t.Fatal("the track was not cached")
			}
			fromCache := get(t, path)
			requirePrimedAfterTracks(t, fromCache)
			requireTimesNear(t, "from the cached copy", packetTimes(t, fromCache), track.want)
			// A player reloading the stream from byte 0 requires the Segment
			// at the same offset; past it, FFmpeg writes a random SegmentUID.
			segmentPayload := bytes.Index(fromSource, []byte{0x18, 0x53, 0x80, 0x67}) + 12
			if !bytes.Equal(fromCache[:segmentPayload], fromSource[:segmentPayload]) {
				t.Fatalf("the cached copy opens differently:\n%x\n%x", fromCache[:segmentPayload], fromSource[:segmentPayload])
			}
		})
	}

	// The first request makes the track's copy and converts it; the next,
	// with the WebVTT cache emptied, converts the copy it finds. Both must
	// match what the media file itself converts to, with its text escaped as
	// the route sends it.
	webVTTTracks := []struct {
		name       string
		movieID    int64
		trackIndex string
		ref        subtitleTrackRef
		// wantCue is a cue FFmpeg writes and wantSent that cue as the route
		// sends it.
		wantCue  string
		wantSent string
	}{
		{
			name: "WebVTT through the copy", movieID: matroskaID, trackIndex: "1",
			ref: subtitleTrackRef{Kind: mediaKindMovie, FileID: matroskaID, StreamIndex: subtitletestutil.MatroskaSubRipStream, SourcePath: fixtures.Matroska},
		},
		{
			// Its container starts at 2 s, which only the media file's
			// conversion subtracts unless the server shifts the copy's.
			name: "WebVTT through the copy of a source with a nonzero start", movieID: shiftedID, trackIndex: "0",
			ref: subtitleTrackRef{Kind: mediaKindMovie, FileID: shiftedID, StreamIndex: subtitletestutil.MatroskaSubRipStream, SourcePath: fixtures.ShiftedMatroska},
		},
		{
			// A SubRip copy would break one cue's line and drop text from
			// another, so the request keeps the media file's own conversion.
			name: "a WebVTT track from its kept WebVTT", movieID: matroskaID, trackIndex: "3",
			ref:     subtitleTrackRef{Kind: mediaKindMovie, FileID: matroskaID, StreamIndex: subtitletestutil.MatroskaWebVTTStream, SourcePath: fixtures.Matroska, AsWebVTT: true},
			wantCue: "I <3 you > everybody", wantSent: "I &lt;3 you > everybody",
		},
		{
			name: "a WebVTT track from its kept WebVTT, source with a nonzero start", movieID: shiftedID, trackIndex: "1",
			ref:     subtitleTrackRef{Kind: mediaKindMovie, FileID: shiftedID, StreamIndex: subtitletestutil.MatroskaWebVTTStream, SourcePath: fixtures.ShiftedMatroska, AsWebVTT: true},
			wantCue: "First <br> second", wantSent: "First &lt;br> second",
		},
	}
	for _, track := range webVTTTracks {
		t.Run(track.name, func(t *testing.T) {
			const startSec = 3.5
			unshifted, _, extractErr := realFFmpeg.ExtractSubtitleAsWebVTT(t.Context(), track.ref.SourcePath, track.ref.StreamIndex)
			must.NoErr(t, extractErr, "convert the media file")
			hasCue := bytes.Contains(unshifted, []byte("-->")) && bytes.Contains(unshifted, []byte(track.wantCue))
			if !hasCue {
				t.Fatalf("no cues to compare, or none reading %q:\n%s", track.wantCue, unshifted)
			}
			fromMediaFile := helpers.ShiftWebVTT(helpers.EscapeWebVTTText(unshifted), startSec)
			hasShiftedCue := bytes.Contains(fromMediaFile, []byte("-->"))
			if !hasShiftedCue {
				t.Fatalf("no cues left to compare after the shift:\n%s", fromMediaFile)
			}
			vttPath := fmt.Sprintf("/api/movies/%d/subtitles/%s/web.vtt?start=%g", track.movieID, track.trackIndex, startSec)
			fromNewCopy := get(t, vttPath)
			if !bytes.Equal(fromNewCopy, fromMediaFile) {
				t.Fatalf("WebVTT differs:\nmedia file:\n%s\nnew copy:\n%s", fromMediaFile, fromNewCopy)
			}
			sentEscaped := bytes.Contains(fromNewCopy, []byte(track.wantSent))
			if !sentEscaped {
				t.Fatalf("no cue sent as %q:\n%s", track.wantSent, fromNewCopy)
			}
			published := app.cachedSubtitleTrack(track.ref)
			if published == "" {
				t.Fatal("the request left no copy of the track")
			}

			app.SubtitleVTTCache.entries.Flush()
			fromCache := get(t, vttPath)
			if !bytes.Equal(fromCache, fromMediaFile) {
				t.Fatalf("WebVTT differs:\nmedia file:\n%s\ncache:\n%s", fromMediaFile, fromCache)
			}
		})
	}

	// What the escape rests on: FFmpeg's SubRip decoder passes WebVTT markup
	// with a class, and a timestamp, on as text, which a browser reads as the
	// markup it is, beside text with a "<" that is no markup at all.
	t.Run("markup a SubRip file carries is sent as markup", func(t *testing.T) {
		srt := "1\n00:00:01,000 --> 00:00:02,000\n<c.yellow>a</c> <c>b</c>\n" +
			"<00:00:01.280><c> hello</c><00:00:01.600><c> world</c>\n<v.speaker Alice < Bob>hi\n1 < 2 & 3 > 2\n\n"
		srtPath := filepath.Join(t.TempDir(), "markup.srt")
		must.NoErr(t, os.WriteFile(srtPath, []byte(srt), 0o600), "write the SubRip file")

		converted, _, convertErr := realFFmpeg.ExtractSubtitleAsWebVTT(t.Context(), srtPath, 0)

		must.NoErr(t, convertErr, "convert the SubRip file")
		sent := helpers.EscapeWebVTTText(converted)
		wantCue := "<c.yellow>a b\n<00:00:01.280> hello<00:00:01.600> world\n<v.speaker Alice < Bob>hi\n1 &lt; 2 & 3 > 2\n"
		sentAsMarkup := bytes.Contains(sent, []byte(wantCue))
		if !sentAsMarkup {
			t.Fatalf("sent:\n%s\nwant a cue reading:\n%s\nFFmpeg wrote:\n%s", sent, wantCue, converted)
		}
	})

	// FFmpeg exits 0 on a file that ends early and logs that it did. The copy
	// of such a read is not kept, yet answers the request that made it; the
	// next read gives as many bytes, and its copy is kept.
	t.Run("a file that ends early is copied once its read repeats", func(t *testing.T) {
		whole, readErr := os.ReadFile(fixtures.Matroska)
		must.NoErr(t, readErr, "read the fixture")
		truncated := filepath.Join(t.TempDir(), "truncated.mkv")
		must.NoErr(t, os.WriteFile(truncated, whole[:len(whole)*2/3], 0o600), "write the truncated file")
		truncatedID := insertTestHLSMovieFixtureAt(t, app, "h264", 180, truncated, "mkv")
		insertTestSubtitle(t, app, truncatedID, subtitletestutil.MatroskaSubRipStream, "subrip", "spa")
		ref := subtitleTrackRef{Kind: mediaKindMovie, FileID: truncatedID, StreamIndex: subtitletestutil.MatroskaSubRipStream, SourcePath: truncated}
		vttPath := fmt.Sprintf("/api/movies/%d/subtitles/0/web.vtt", truncatedID)

		fromUnkeptCopy := get(t, vttPath)

		hasCue := bytes.Contains(fromUnkeptCopy, []byte("-->"))
		if !hasCue {
			t.Fatalf("no cues from the file that ends early:\n%s", fromUnkeptCopy)
		}
		keptAfterFirst := app.cachedSubtitleTrack(resolvedNow(app, ref))
		must.Eq(t, "copy left by the first read of a file that ends early", keptAfterFirst, "")

		app.SubtitleVTTCache.entries.Flush()
		fromKeptCopy := get(t, vttPath)

		must.Eq(t, "WebVTT from the second read, against the first's", string(fromKeptCopy), string(fromUnkeptCopy))
		keptAfterSecond := app.cachedSubtitleTrack(resolvedNow(app, ref))
		if keptAfterSecond == "" {
			t.Fatal("the second read, which gave as much, left no copy")
		}
	})
}

func requireTimesNear(t *testing.T, label string, got []float64, want []float64) {
	t.Helper()
	matches := len(got) == len(want)
	for i := 0; matches && i < len(got); i++ {
		matches = math.Abs(got[i]-want[i]) <= 0.001
	}
	if !matches {
		t.Fatalf("%s: packet times %v, want %v", label, got, want)
	}
}
