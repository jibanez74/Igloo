//go:build externalbin

package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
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
	// match what the media file itself converts to: Igloo's FFmpeg escapes the
	// text of a cue, and the route must not escape it again.
	webVTTTracks := []struct {
		name       string
		movieID    int64
		trackIndex string
		ref        subtitleTrackRef
		// A cue as FFmpeg writes it and the route sends it.
		wantCue string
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
			// A SubRip copy would break a cue's line at a <br> that is text,
			// so the request keeps the media file's own conversion. The
			// viewer sees "I <3 you > everybody".
			name: "a WebVTT track from its kept WebVTT", movieID: matroskaID, trackIndex: "3",
			ref:     subtitleTrackRef{Kind: mediaKindMovie, FileID: matroskaID, StreamIndex: subtitletestutil.MatroskaWebVTTStream, SourcePath: fixtures.Matroska, AsWebVTT: true},
			wantCue: "I &lt;3 you &gt; everybody",
		},
		{
			// The viewer sees "First <br> second", on one line.
			name: "a WebVTT track from its kept WebVTT, source with a nonzero start", movieID: shiftedID, trackIndex: "1",
			ref:     subtitleTrackRef{Kind: mediaKindMovie, FileID: shiftedID, StreamIndex: subtitletestutil.MatroskaWebVTTStream, SourcePath: fixtures.ShiftedMatroska, AsWebVTT: true},
			wantCue: "First &lt;br&gt; second",
		},
	}
	for _, track := range webVTTTracks {
		t.Run(track.name, func(t *testing.T) {
			const startSec = 3.5
			unshifted, _, extractErr := realFFmpeg.ExtractSubtitleAsWebVTT(t.Context(), track.ref.SourcePath, track.ref.StreamIndex)
			must.NoErr(t, extractErr, "convert the media file")
			fromMediaFile := helpers.ShiftWebVTT(unshifted, startSec)
			hasCue := bytes.Contains(fromMediaFile, []byte("-->")) && bytes.Contains(fromMediaFile, []byte(track.wantCue))
			if !hasCue {
				t.Fatalf("no cues to compare after the shift, or none reading %q:\n%s\nFFmpeg wrote:\n%s", track.wantCue, fromMediaFile, unshifted)
			}
			vttPath := fmt.Sprintf("/api/movies/%d/subtitles/%s/web.vtt?start=%g", track.movieID, track.trackIndex, startSec)
			fromNewCopy := get(t, vttPath)
			if !bytes.Equal(fromNewCopy, fromMediaFile) {
				t.Fatalf("WebVTT differs:\nmedia file:\n%s\nnew copy:\n%s", fromMediaFile, fromNewCopy)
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

	// Between two formats FFmpeg holds a hard space as "\h", which a TV app would
	// show as those two characters. An empty line ends the cue there.
	t.Run("a WebVTT track's hard space and line of only a tag", func(t *testing.T) {
		ref := subtitleTrackRef{Kind: mediaKindMovie, FileID: matroskaID, StreamIndex: subtitletestutil.MatroskaWebVTTStream, SourcePath: fixtures.Matroska, ConvertToSubRip: true}
		requireText := func(label string, body []byte, want string) {
			t.Helper()
			hasText := bytes.Contains(body, []byte(want))
			if !hasText {
				t.Errorf("%s does not hold %q", label, want)
			}
		}

		requireText("the stream", get(t, movieSubtitleStreamPath(matroskaID, "3", "")), "Three\u00a0four\nfive")
		app.cacheSubtitleTrack(ref)
		copied, readErr := os.ReadFile(app.cachedSubtitleTrack(ref))
		must.NoErr(t, readErr, "read the cached copy")
		requireText("the cached copy", copied, "Three\u00a0four\nfive")
		requireText("the WebVTT", get(t, fmt.Sprintf("/api/movies/%d/subtitles/3/web.vtt", matroskaID)), "Three four\nfive")
	})

	makeSource := func(t *testing.T, name string, subtitles string, args ...string) string {
		t.Helper()
		dir := t.TempDir()
		subtitlePath := filepath.Join(dir, name)
		must.NoErr(t, os.WriteFile(subtitlePath, []byte(subtitles), 0o600), "write the subtitles")
		sourcePath := filepath.Join(dir, args[len(args)-1])
		command := append([]string{"-v", "error", "-i", subtitlePath}, args[:len(args)-1]...)
		output, runErr := exec.Command(ffmpegPath, append(command, sourcePath)...).CombinedOutput()
		must.NoErr(t, runErr, "make the media file: "+string(output))
		return sourcePath
	}

	// The copy keeps the file's own text; the "\h" is replaced as it is sent.
	t.Run("a SubRip track's hard space spelled as in ASS", func(t *testing.T) {
		sourcePath := makeSource(t, "hard-space.srt",
			"1\n00:00:01,000 --> 00:00:02,000\n\\hOne\\htwo {\\an8}<i>three</i>\n\n"+
				"2\n00:00:03,000 --> 00:00:04,000\nFour\\h\n\n",
			"-c:s", "copy", "hard-space.mkv")
		movieID := insertTestHLSMovieFixtureAt(t, app, "h264", 180, sourcePath, "mkv")
		insertTestSubtitle(t, app, movieID, 0, "subrip", "eng")
		ref := subtitleTrackRef{Kind: mediaKindMovie, FileID: movieID, SourcePath: sourcePath}
		requireHardSpaces := func(label string, stream []byte) {
			t.Helper()
			hasFirst := bytes.Contains(stream, []byte("\u00a0One\u00a0two {\\an8}<i>three</i>"))
			hasSecond := bytes.Contains(stream, []byte("Four\u00a0"))
			hasEscape := bytes.Contains(stream, []byte(`\h`))
			if !hasFirst || !hasSecond || hasEscape {
				t.Errorf("%s: first cue %t, second cue %t, \"\\h\" left %t:\n%q", label, hasFirst, hasSecond, hasEscape, stream)
			}
			requireTimesNear(t, label, packetTimes(t, stream), []float64{1, 3})
			// FFmpeg's demuxer reads past a wrong checksum without a word.
			must.Eq(t, label+": Clusters matching their checksum", countChecksummedClusters(t, stream), 2)
		}

		requireHardSpaces("from the media file", get(t, movieSubtitleStreamPath(movieID, "0", "")))
		app.cacheSubtitleTrack(ref)
		copied, readErr := os.ReadFile(app.cachedSubtitleTrack(ref))
		must.NoErr(t, readErr, "read the cached copy")
		must.Eq(t, "file's text in the cached copy", bytes.Contains(copied, []byte(`\hOne\htwo`)), true)
		requireHardSpaces("from the cached copy", get(t, movieSubtitleStreamPath(movieID, "0", "")))
	})

	// The copy a stream leaves is SubRip, which drops what looks like a
	// declaration or a comment.
	t.Run("an MP4 track that quotes XML, after a stream left its copy", func(t *testing.T) {
		sourcePath := makeSource(t, "quotes.vtt",
			"WEBVTT\n\n00:01.000 --> 00:02.000\nuse &lt;?xml version=\"1.0\"?&gt; and &lt;!-- b --&gt; here\n",
			"-c:s", "mov_text", "quotes.mp4")
		movieID := insertTestHLSMovieFixtureAt(t, app, "h264", 180, sourcePath, "mp4")
		insertTestSubtitle(t, app, movieID, 0, "mov_text", "eng")
		ref := subtitleTrackRef{Kind: mediaKindMovie, FileID: movieID, SourcePath: sourcePath, ConvertToSubRip: true}
		app.cacheSubtitleTrack(ref)
		if app.cachedSubtitleTrack(ref) == "" {
			t.Fatal("the track was not cached")
		}

		vtt := get(t, fmt.Sprintf("/api/movies/%d/subtitles/0/web.vtt", movieID))

		hasQuotes := bytes.Contains(vtt, []byte("use &lt;?xml version=\"1.0\"?&gt; and &lt;!-- b --&gt; here"))
		if !hasQuotes {
			t.Fatalf("the quoted text is gone:\n%s", vtt)
		}
		if app.cachedSubtitleTrack(ref) == "" {
			t.Fatal("the request removed the stream's copy")
		}
	})

	// The viewer sees none of the WebVTT tags a SubRip file carries, and all of
	// its words in angle brackets. A voice tag with a "<" in the speaker's name
	// is no tag to FFmpeg, so the viewer sees that one whole. A cue goes on after a
	// blank line.
	t.Run("a SubRip file's words in angle brackets are sent as text, without its WebVTT tags", func(t *testing.T) {
		srt := "1\n00:00:01,000 --> 00:00:02,000\n<c.yellow>a</c> <c>b</c>\n" +
			"<00:00:01.280><c> hello</c><00:00:01.600><c> world</c>\n<v.speaker Alice>hey\n<v.speaker Alice < Bob>hi\n" +
			"1 < 2 & 3 > 2\nI <3 you > <y> <i>all</i>\n\n" +
			"2\n00:00:03,000 --> 00:00:04,000\nbefore\n \nafter\n\n" +
			"3\n00:00:05,000 --> 00:00:06,000\n< i>slanted\n\n" +
			"4\n00:00:07,000 --> 00:00:08,000\nif (a <v && b > d)\n\n"
		srtPath := filepath.Join(t.TempDir(), "markup.srt")
		must.NoErr(t, os.WriteFile(srtPath, []byte(srt), 0o600), "write the SubRip file")

		converted, _, convertErr := realFFmpeg.ExtractSubtitleAsWebVTT(t.Context(), srtPath, 0)

		must.NoErr(t, convertErr, "convert the SubRip file")
		wantCue := " --> 00:02.000\na b\n hello world\nhey\n&lt;v.speaker Alice &lt; Bob&gt;hi\n" +
			"1 &lt; 2 & 3 &gt; 2\nI &lt;3 you &gt; &lt;y&gt; <i>all</i>\n\n" +
			"00:03.000 --> 00:04.000\nbefore\nafter\n\n" +
			"00:05.000 --> 00:06.000\n<i>slanted</i>\n\n" +
			"00:07.000 --> 00:08.000\nif (a &lt;v && b &gt; d)\n"
		hasCue := bytes.Contains(converted, []byte(wantCue))
		if !hasCue {
			t.Fatalf("FFmpeg wrote:\n%s\nwant cues reading:\n%s", converted, wantCue)
		}
		sent := helpers.EscapeWebVTTText(converted)
		must.Eq(t, "sent, against what FFmpeg wrote", string(sent), string(converted))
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

// Fails on a Cluster that does not match the CRC-32 FFmpeg opens it with. The
// server's own primer Cluster has none. The Clusters must be short enough for a
// size of one byte.
func countChecksummedClusters(t *testing.T, stream []byte) int {
	t.Helper()
	clusters := bytes.Split(stream, []byte{0x1F, 0x43, 0xB6, 0x75})
	matching := 0
	for _, cluster := range clusters[1:] {
		payload := cluster[1:]
		size := int(cluster[0] & 0x7F)
		hasShortSize := cluster[0]&0x80 != 0 && size <= len(payload)
		must.Eq(t, "Cluster with a size of one byte", hasShortSize, true)
		payload = payload[:size]
		hasChecksum := bytes.HasPrefix(payload, []byte{0xBF, 0x84})
		if !hasChecksum {
			continue
		}
		must.Eq(t, "Cluster's checksum", binary.LittleEndian.Uint32(payload[2:6]), crc32.ChecksumIEEE(payload[6:]))
		matching++
	}
	return matching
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
