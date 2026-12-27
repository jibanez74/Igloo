package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

func TestSessionPlaylistDurationSec(t *testing.T) {
	tests := []struct {
		name    string
		session *HLSSession
		want    float64
	}{
		{
			name:    "nil session",
			session: nil,
			want:    0,
		},
		{
			name: "full session keeps total duration",
			session: &HLSSession{
				DurationSec: 7200,
				StartSec:    0,
			},
			want: 7200,
		},
		{
			name: "rebased session uses remaining duration",
			session: &HLSSession{
				DurationSec: 7200,
				StartSec:    6591,
			},
			want: 609,
		},
		{
			name: "start beyond duration clamps to zero",
			session: &HLSSession{
				DurationSec: 10,
				StartSec:    20,
			},
			want: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sessionPlaylistDurationSec(tt.session)
			must.Eq(t, "sessionPlaylistDurationSec()", got, tt.want)
		})
	}
}

func TestBuildHLSPlaylistBody(t *testing.T) {
	t.Run("synthesizes a transcode playlist and rewrites its URLs", func(t *testing.T) {
		session := &HLSSession{DurationSec: 12, CopyVideo: false, TempDir: t.TempDir()}
		seedReadyInitSegment(t, session.TempDir)
		generated, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?audio_track=0")
		must.NoErr(t, err, "unexpected error")
		if !strings.Contains(generated, "segment_0.m4s?audio_track=0") {
			t.Fatalf("generated playlist did not include rewritten segment URL: %s", generated)
		}

		session.FinalPlaylist = "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:4,\nsegment_0.m4s\n"
		finalized, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?audio_track=1")
		must.NoErr(t, err, "unexpected error")
		if !strings.Contains(finalized, "/api/hls/init.mp4?audio_track=1") {
			t.Fatalf("final playlist did not rewrite init URL: %s", finalized)
		}
		if !strings.Contains(finalized, "/api/hls/segment_0.m4s?audio_track=1") {
			t.Fatalf("final playlist did not rewrite segment URL: %s", finalized)
		}
	})

	// A copy-video session's segments split on source keyframes, so the playlist
	// has to come from FFmpeg. Synthesizing one advertises durations FFmpeg never
	// produced and segments that will never exist (audit H1/H2).
	t.Run("copy-video serves FFmpeg's own playlist", func(t *testing.T) {
		tempDir := t.TempDir()
		livePlaylist := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:10\n" +
			"#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-MAP:URI=\"init.mp4\"\n" +
			"#EXTINF:8.466792,\nsegment_0.m4s\n#EXTINF:6.006000,\nsegment_1.m4s\n"

		writeErr := os.WriteFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME), []byte(livePlaylist), 0o644)
		must.NoErr(t, writeErr, "failed to seed playlist")

		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: tempDir}

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?start=0")
		must.NoErr(t, err, "unexpected error")

		if !strings.Contains(playlist, "#EXTINF:8.466792,") {
			t.Fatalf("real segment duration was not preserved: %s", playlist)
		}
		if strings.Contains(playlist, "#EXTINF:4.000000,") {
			t.Fatalf("playlist still contains synthesized 4s durations: %s", playlist)
		}
		if strings.Count(playlist, ".m4s?start=0") != 2 {
			t.Fatalf("expected exactly the two real segments, got: %s", playlist)
		}
		if strings.Contains(playlist, "#EXT-X-ENDLIST") {
			t.Fatalf("a still-encoding session must not be advertised as complete: %s", playlist)
		}
		if !strings.HasPrefix(playlist, "#EXTM3U\n"+hlsStartAtBeginningTag+"\n") {
			t.Fatalf("a live playlist must start players at its first segment: %s", playlist)
		}
	})

	// Without a published playlist the request must not fall back to a synthesized
	// one; it retries instead.
	t.Run("copy-video without a playlist yet is retryable", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: t.TempDir()}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err := buildHLSPlaylistBody(ctx, session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected the abandoned request to stop waiting, got %v", err)
		}
	})

	// A copy-video session that exits cleanly without output must 404 rather than
	// hand back a playlist describing segments that do not exist.
	t.Run("copy-video that exited without a playlist reports an empty session", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: t.TempDir()}
		session.Exited = true

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionEmpty) {
			t.Fatalf("expected an empty-session error, got %v", err)
		}
	})

	// onExit publishes FinalPlaylist before it marks the session exited, so a
	// session that finishes mid-request still serves its real playlist.
	t.Run("copy-video prefers a published final playlist", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: t.TempDir()}
		session.FinalPlaylist = "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n" +
			"#EXTINF:8.466792,\nsegment_0.m4s\n#EXT-X-ENDLIST\n"

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?start=0")
		must.NoErr(t, err, "unexpected error")
		if !strings.Contains(playlist, "/api/hls/init.mp4?start=0") {
			t.Fatalf("final playlist did not rewrite init URL: %s", playlist)
		}
		// A VOD playlist already starts at its beginning.
		if strings.Contains(playlist, "#EXT-X-START") {
			t.Fatalf("a final playlist needs no start tag: %s", playlist)
		}
		if !strings.Contains(playlist, "/api/hls/segment_0.m4s?start=0") {
			t.Fatalf("final playlist did not rewrite segment URL: %s", playlist)
		}
	})

	// The exit queues for the lock behind the first of the build's two reads.
	// Taking it back once makes the mutex starve, which serves waiters in turn.
	t.Run("a session that finishes between the two reads is served", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: t.TempDir()}
		session.ExitMu.Lock()

		built := make(chan error, 1)
		go func() {
			_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
			built <- err
		}()
		time.Sleep(20 * time.Millisecond)
		go func() {
			session.ExitMu.Lock()
			session.FinalPlaylist = "#EXTM3U\n#EXTINF:4,\nsegment_0.m4s\n#EXT-X-ENDLIST\n"
			session.Exited = true
			session.ExitMu.Unlock()
		}()
		time.Sleep(20 * time.Millisecond)
		session.ExitMu.Unlock()
		session.ExitMu.Lock()
		time.Sleep(20 * time.Millisecond)
		session.ExitMu.Unlock()

		err := <-built
		must.NoErr(t, err, "the stream that finished")
	})

	t.Run("copy-video that exited with an error reports a failed session", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: t.TempDir()}
		session.Exited = true
		session.ExitErr = errors.New("ffmpeg exited 1")

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionFailed) {
			t.Fatalf("expected a failed-session error, got %v", err)
		}
	})

	// A stop kills FFmpeg before it may have written playlist.m3u8; that is a
	// lost session, which clients rebase on, not a failed one.
	t.Run("a stopped session reports a lost session", func(t *testing.T) {
		for _, copyVideo := range []bool{true, false} {
			session := &HLSSession{DurationSec: 600, CopyVideo: copyVideo, TempDir: t.TempDir()}
			session.Exited = true
			session.ExitErr = errors.New("signal: killed")
			session.ExpectedStop = true

			_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
			if !errors.Is(err, errHLSSessionNotFound) {
				t.Fatalf("copy video %v: expected a session-not-found error, got %v", copyVideo, err)
			}
		}
	})

	// The live playlist file outlives the process that was appending to it. It
	// has no ENDLIST, so serving it to a dead session leaves the client
	// reloading a playlist that will never grow while playback sits stalled
	// with no error reported.
	t.Run("copy-video that died does not serve its unterminated live playlist", func(t *testing.T) {
		tempDir := t.TempDir()
		live := "#EXTM3U\n#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-MAP:URI=\"init.mp4\"\n" +
			"#EXTINF:4.000000,\nsegment_0.m4s\n"
		writeErr := os.WriteFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME), []byte(live), 0o644)
		must.NoErr(t, writeErr, "failed to write live playlist")

		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: tempDir}
		session.Exited = true
		session.ExitErr = errors.New("ffmpeg exited 1")

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionFailed) {
			t.Fatalf("expected a failed-session error, got %v", err)
		}
	})

	// Synthesizing describes output FFmpeg has not produced yet, which is only
	// true while it is still running. A dead transcode used to be handed back a
	// complete playlist, so the client discovered the failure only by waiting
	// out every segment request in turn.
	t.Run("transcode that exited with an error reports a failed session", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, TempDir: t.TempDir()}
		session.Exited = true
		session.ExitErr = errors.New("ffmpeg exited 1")

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionFailed) {
			t.Fatalf("expected a failed-session error, got %v", err)
		}
	})

	t.Run("transcode that exited without a playlist reports an empty session", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, TempDir: t.TempDir()}
		session.Exited = true

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionEmpty) {
			t.Fatalf("expected an empty-session error, got %v", err)
		}
	})

	t.Run("running transcode still gets a synthesized playlist", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, TempDir: t.TempDir()}
		seedReadyInitSegment(t, session.TempDir)

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?start=0")
		must.NoErr(t, err, "unexpected error")
		if !strings.Contains(playlist, "/api/hls/segment_0.m4s?start=0") {
			t.Fatalf("synthesized playlist missing segment URL: %s", playlist)
		}
	})

	// A synthesized playlist only describes real output once FFmpeg has
	// started producing it. Answering before the init segment exists handed a
	// transcode whose encoder died during startup a complete playlist followed
	// by 500s on init.mp4, which no client recovers from.
	t.Run("transcode without an init segment yet is retryable", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, TempDir: t.TempDir()}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err := buildHLSPlaylistBody(ctx, session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected the abandoned request to stop waiting, got %v", err)
		}
	})

	t.Run("transcode that dies during startup reports a failed session", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, TempDir: t.TempDir()}

		go func() {
			time.Sleep(50 * time.Millisecond)
			session.ExitMu.Lock()
			session.Exited = true
			session.ExitErr = errors.New("ffmpeg exited 1")
			session.ExitMu.Unlock()
		}()

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionFailed) {
			t.Fatalf("expected a failed-session error, got %v", err)
		}
	})

	t.Run("transcode serves the playlist as soon as the init segment is ready", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, TempDir: t.TempDir()}

		seeded := make(chan error, 1)
		go func() {
			time.Sleep(50 * time.Millisecond)
			seeded <- writeReadyInitSegment(session.TempDir)
		}()

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?start=0")
		must.NoErr(t, err, "unexpected error")
		seedErr := <-seeded
		must.NoErr(t, seedErr)
		if !strings.Contains(playlist, "/api/hls/segment_0.m4s?start=0") {
			t.Fatalf("late playlist was not served: %s", playlist)
		}
	})

	// The session's frame rate sizes the playlist: a 40.005 s transcode at
	// 24 fps ends on its 960th frame, so FFmpeg writes ten segments, not the
	// eleven that ceil(duration / 4) would list.
	t.Run("transcode playlist stops at the last video frame", func(t *testing.T) {
		session := &HLSSession{DurationSec: 40.005, SourceFrameRate: 24, TempDir: t.TempDir()}
		seedReadyInitSegment(t, session.TempDir)

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		must.NoErr(t, err, "unexpected error")
		if got := strings.Count(playlist, "#EXTINF:"); got != 10 {
			t.Fatalf("segment count = %d, want 10:\n%s", got, playlist)
		}
		if strings.Contains(playlist, "segment_10.m4s") {
			t.Fatalf("playlist lists a segment FFmpeg never writes:\n%s", playlist)
		}
	})

	t.Run("copy-video serves the playlist as soon as FFmpeg publishes it", func(t *testing.T) {
		tempDir := t.TempDir()
		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: tempDir}

		published := make(chan error, 1)
		go func() {
			time.Sleep(50 * time.Millisecond)
			livePlaylist := "#EXTM3U\n#EXT-X-TARGETDURATION:10\n#EXT-X-MAP:URI=\"init.mp4\"\n" +
				"#EXTINF:8.466792,\nsegment_0.m4s\n"
			published <- os.WriteFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME), []byte(livePlaylist), 0o644)
		}()

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?start=0")
		must.NoErr(t, err, "unexpected error")
		publishErr := <-published
		must.NoErr(t, publishErr, "publish live playlist")
		if !strings.Contains(playlist, "/api/hls/segment_0.m4s?start=0") {
			t.Fatalf("late playlist was not served: %s", playlist)
		}
	})

	// A session that seeks past the end of a stream exits cleanly having written
	// one empty segment, which FFmpeg declares as `#EXTINF:0.000000` under an
	// invalid `#EXT-X-TARGETDURATION:0`. Serving that would be a valid-looking
	// manifest for unplayable media.
	t.Run("copy-video rejects a degenerate zero-duration playlist", func(t *testing.T) {
		tempDir := t.TempDir()
		degenerate := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:0\n" +
			"#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-MAP:URI=\"init.mp4\"\n" +
			"#EXTINF:0.000000,\nsegment_0.m4s\n#EXT-X-ENDLIST\n"

		writeErr := os.WriteFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME), []byte(degenerate), 0o644)
		must.NoErr(t, writeErr, "failed to seed playlist")

		session := &HLSSession{DurationSec: 30, CopyVideo: true, TempDir: tempDir}
		session.Exited = true

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionEmpty) {
			t.Fatalf("expected an empty session to be reported as producing nothing, got %v", err)
		}
	})

	// The same past-the-end exit exists for transcodes: onExit publishes whatever
	// FFmpeg wrote, so a finalized playlist can still describe nothing playable.
	t.Run("transcode rejects a degenerate zero-duration final playlist", func(t *testing.T) {
		session := &HLSSession{DurationSec: 30, CopyVideo: false, TempDir: t.TempDir()}
		session.FinalPlaylist = "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:0\n" +
			"#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:0.000000,\nsegment_0.m4s\n#EXT-X-ENDLIST\n"
		session.Exited = true

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionEmpty) {
			t.Fatalf("expected an unplayable final playlist to be reported as empty, got %v", err)
		}
	})
}

func TestHasPlayableSegment(t *testing.T) {
	cases := []struct {
		name     string
		playlist string
		want     bool
	}{
		{"real segment", "#EXTINF:8.466792,\nsegment_0.m4s\n", true},
		{"zero duration only", "#EXTINF:0.000000,\nsegment_0.m4s\n", false},
		{"no segments", "#EXTM3U\n#EXT-X-TARGETDURATION:4\n", false},
		{"zero then real", "#EXTINF:0.000000,\nseg0\n#EXTINF:4.000000,\nseg1\n", true},
		{"malformed duration", "#EXTINF:abc,\nsegment_0.m4s\n", false},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := hasPlayableSegment(testCase.playlist)
			must.Eq(t, "hasPlayableSegment", got, testCase.want)
		})
	}
}

func TestBuildHLSAssetQuerySuffix(t *testing.T) {
	// Legacy requests must keep producing exactly the same asset URLs: no
	// audio_codec or audio_channels parameter may appear.
	got := buildHLSAssetQuerySuffix(hlsAssetQueryParams{
		AudioTrack:      testIntPtr(2),
		StartSec:        testIntPtr(120),
		PlaybackSession: testPlaybackSessionID,
		Reload:          "7",
	})

	if got != "?audio_track=2&playback_session="+testPlaybackSessionID+"&reload=7&start=120" {
		t.Fatalf("buildHLSAssetQuerySuffix() = %q", got)
	}

	// An explicit audio profile rides on every asset URL alongside the existing
	// parameters, in url.Values' deterministic (sorted) encoding.
	got = buildHLSAssetQuerySuffix(hlsAssetQueryParams{
		AudioTrack: testIntPtr(2),
		AudioProfile: &helpers.HLSAudioProfileRequest{
			Codec:       helpers.HLSAudioCodecEAC3,
			MaxChannels: 6,
		},
		StartSec:        testIntPtr(120),
		PlaybackSession: testPlaybackSessionID,
		Reload:          "7",
	})

	if got != "?audio_channels=6&audio_codec=eac3&audio_track=2&playback_session="+testPlaybackSessionID+"&reload=7&start=120" {
		t.Fatalf("buildHLSAssetQuerySuffix() with audio profile = %q", got)
	}

	// video_codecs is part of the session key, so it rides along too.
	got = buildHLSAssetQuerySuffix(hlsAssetQueryParams{
		AudioTrack:      testIntPtr(2),
		VideoCodecs:     helpers.HLSVideoCodecs{HEVC: true},
		StartSec:        testIntPtr(120),
		PlaybackSession: testPlaybackSessionID,
	})

	if got != "?audio_track=2&playback_session="+testPlaybackSessionID+"&start=120&video_codecs=hevc" {
		t.Fatalf("buildHLSAssetQuerySuffix() with video codecs = %q", got)
	}
}

func TestFinalizeEventPlaylist(t *testing.T) {
	tests := []struct {
		name             string
		input            string
		wantVOD          bool
		wantEndlistCount int
	}{
		{
			name:             "converts EVENT to VOD and appends ENDLIST",
			input:            "#EXTM3U\n#EXT-X-PLAYLIST-TYPE:EVENT\n#EXTINF:4.0,\nsegment_0.m4s\n",
			wantVOD:          true,
			wantEndlistCount: 1,
		},
		{
			name:             "does not duplicate an existing ENDLIST",
			input:            "#EXTM3U\n#EXT-X-PLAYLIST-TYPE:EVENT\n#EXTINF:4.0,\nsegment_0.m4s\n#EXT-X-ENDLIST\n",
			wantVOD:          true,
			wantEndlistCount: 1,
		},
		{
			// No EVENT tag means the playlist is already on-demand: it must be
			// left alone apart from the ENDLIST terminator.
			name:             "no EVENT tag leaves the playlist type untouched",
			input:            "#EXTM3U\n#EXTINF:4.0,\nsegment_0.m4s\n",
			wantVOD:          false,
			wantEndlistCount: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := finalizeEventPlaylist(tt.input)

			if strings.Contains(got, "#EXT-X-PLAYLIST-TYPE:EVENT") {
				t.Errorf("EVENT type survived finalization:\n%s", got)
			}
			hasVOD := strings.Contains(got, "#EXT-X-PLAYLIST-TYPE:VOD")
			if hasVOD != tt.wantVOD {
				t.Errorf("contains VOD type = %v, want %v:\n%s", hasVOD, tt.wantVOD, got)
			}
			if count := strings.Count(got, "#EXT-X-ENDLIST"); count != tt.wantEndlistCount {
				t.Errorf("#EXT-X-ENDLIST count = %d, want %d", count, tt.wantEndlistCount)
			}
		})
	}
}

func TestStartLivePlaylistAtBeginning(t *testing.T) {
	live := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-PLAYLIST-TYPE:EVENT\n#EXTINF:4.000000,\nsegment_0.m4s\n"

	pinned := startLivePlaylistAtBeginning(live)
	want := "#EXTM3U\n" + hlsStartAtBeginningTag + "\n#EXT-X-VERSION:7\n"
	if !strings.HasPrefix(pinned, want) {
		t.Fatalf("start tag must follow the header:\n%s", pinned)
	}
	if strings.Count(pinned, "#EXT-X-START") != 1 {
		t.Fatalf("expected exactly one start tag:\n%s", pinned)
	}

	// The tag may appear only once per playlist.
	if again := startLivePlaylistAtBeginning(pinned); again != pinned {
		t.Fatalf("a playlist that already has a start tag must be left alone:\n%s", again)
	}
}

func TestRewritePlaylistURLs(t *testing.T) {
	playlist := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-VERSION:7",
		"#EXT-X-INDEPENDENT-SEGMENTS",
		"#EXT-X-TARGETDURATION:8",
		"#EXT-X-MEDIA-SEQUENCE:0",
		"#EXT-X-PLAYLIST-TYPE:VOD",
		fmt.Sprintf(`#EXT-X-MAP:URI="%s"`, helpers.HLS_INIT_FILENAME),
		"#EXTINF:4.000000,",
		"segment_0.m4s",
		"#EXTINF:4.000000,",
		"segment_1.m4s",
		"#EXT-X-ENDLIST",
		"",
	}, "\n")

	baseURL := "/api/movies/7/hls/1080p_8mbps/"
	querySuffix := buildHLSAssetQuerySuffix(hlsAssetQueryParams{AudioTrack: testIntPtr(2)})

	got := rewritePlaylistURLs(playlist, baseURL, querySuffix)

	want := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-VERSION:7",
		"#EXT-X-INDEPENDENT-SEGMENTS",
		"#EXT-X-TARGETDURATION:8",
		"#EXT-X-MEDIA-SEQUENCE:0",
		"#EXT-X-PLAYLIST-TYPE:VOD",
		`#EXT-X-MAP:URI="/api/movies/7/hls/1080p_8mbps/init.mp4?audio_track=2"`,
		"#EXTINF:4.000000,",
		"/api/movies/7/hls/1080p_8mbps/segment_0.m4s?audio_track=2",
		"#EXTINF:4.000000,",
		"/api/movies/7/hls/1080p_8mbps/segment_1.m4s?audio_track=2",
		"#EXT-X-ENDLIST",
		"",
		"",
	}, "\n")

	if got != want {
		t.Fatalf("rewritePlaylistURLs() =\n%s\nwant\n%s", got, want)
	}
}

func TestGenerateVODPlaylist(t *testing.T) {
	segDur := float64(helpers.HLS_SEGMENT_TIME_SEC)

	tests := []struct {
		name        string
		durationSec float64
		// frameRate defaults to 24 fps below; zero exercises the unknown-rate
		// fallback.
		frameRate  float64
		audioTrack int
		wantSegs   int
		// wantLastEXTINF pins the trailing segment's advertised duration: a
		// partial tail must be reported at its real length, never a full
		// segment, or the player seeks past the end of the media.
		wantLastEXTINF string
	}{
		{
			name:           "short movie fits in one partial segment",
			durationSec:    3.0,
			audioTrack:     0,
			wantSegs:       1,
			wantLastEXTINF: "#EXTINF:3.000000,",
		},
		{
			name:           "duration on the segment boundary",
			durationSec:    segDur,
			audioTrack:     0,
			wantSegs:       1,
			wantLastEXTINF: "#EXTINF:4.000000,",
		},
		{
			name:           "two full segments",
			durationSec:    segDur * 2,
			audioTrack:     0,
			wantSegs:       2,
			wantLastEXTINF: "#EXTINF:4.000000,",
		},
		{
			name:           "partial last segment",
			durationSec:    segDur*2 + 1,
			audioTrack:     0,
			wantSegs:       3,
			wantLastEXTINF: "#EXTINF:1.000000,",
		},
		{
			name:           "fractional partial last segment",
			durationSec:    segDur + 1.5,
			audioTrack:     0,
			wantSegs:       2,
			wantLastEXTINF: "#EXTINF:1.500000,",
		},
		{
			// A zero-duration movie must still yield a playable manifest rather
			// than an empty one the player rejects outright.
			name:           "zero duration still yields one segment",
			durationSec:    0,
			audioTrack:     0,
			wantSegs:       1,
			wantLastEXTINF: "#EXTINF:0.001000,",
		},
		{
			name:           "alternate audio track in URLs",
			durationSec:    segDur,
			audioTrack:     3,
			wantSegs:       1,
			wantLastEXTINF: "#EXTINF:4.000000,",
		},
		{
			// FFmpeg opens a segment only for a video frame at or past its
			// boundary. A container that outlasts its last frame by a few
			// milliseconds (audio priming, rounding) must not list a segment
			// FFmpeg never writes: every client treats that 404 as a lost
			// session and ends the film in a recovery loop.
			name:           "audio tail past the last frame does not add a segment",
			durationSec:    segDur*10 + 0.005,
			wantSegs:       10,
			wantLastEXTINF: "#EXTINF:4.005000,",
		},
		{
			// 961 frames at 24 fps: the last one sits exactly on the boundary
			// and FFmpeg does open a segment for it.
			name:           "a frame on the boundary does add a segment",
			durationSec:    961.0 / 24.0,
			wantSegs:       11,
			wantLastEXTINF: "#EXTINF:0.041667,",
		},
		{
			name:           "unknown frame rate still drops the sub-frame tail",
			durationSec:    segDur*10 + 0.005,
			frameRate:      0,
			wantSegs:       10,
			wantLastEXTINF: "#EXTINF:4.005000,",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frameRate := tt.frameRate
			if frameRate == 0 && !strings.Contains(tt.name, "unknown frame rate") {
				frameRate = 24
			}
			baseURL := "/api/movies/1/hls/720p_3mbps/"
			querySuffix := buildHLSAssetQuerySuffix(hlsAssetQueryParams{AudioTrack: &tt.audioTrack})
			got := generateVODPlaylist(tt.durationSec, frameRate, baseURL, querySuffix, true)

			if !strings.HasPrefix(got, "#EXTM3U\n") {
				t.Error("playlist must start with #EXTM3U")
			}
			if !strings.Contains(got, "#EXT-X-PLAYLIST-TYPE:VOD") {
				t.Error("playlist must declare VOD type")
			}
			if !strings.Contains(got, "#EXT-X-ENDLIST") {
				t.Error("VOD playlist must include #EXT-X-ENDLIST")
			}
			// Keyframes are forced onto every segment boundary, so the playlist
			// must advertise independently decodable segments.
			if strings.Count(got, "#EXT-X-INDEPENDENT-SEGMENTS\n") != 1 {
				t.Errorf("expected exactly one #EXT-X-INDEPENDENT-SEGMENTS tag, got:\n%s", got)
			}
			if strings.Index(got, "#EXT-X-INDEPENDENT-SEGMENTS") > strings.Index(got, "#EXTINF:") {
				t.Errorf("#EXT-X-INDEPENDENT-SEGMENTS must precede the first #EXTINF, got:\n%s", got)
			}

			// Transcode sessions force keyframes on segment boundaries, so the
			// target duration is twice the nominal segment time.
			wantTarget := fmt.Sprintf("#EXT-X-TARGETDURATION:%d", helpers.HLS_SEGMENT_TIME_SEC*2)
			if !strings.Contains(got, wantTarget) {
				t.Errorf("expected target duration %q, got:\n%s", wantTarget, got)
			}

			initURI := fmt.Sprintf(`URI="%s%s%s"`, baseURL, helpers.HLS_INIT_FILENAME, querySuffix)
			if !strings.Contains(got, initURI) {
				t.Errorf("expected init map URI %q", initURI)
			}

			var extinf []string
			for line := range strings.SplitSeq(got, "\n") {
				if strings.HasPrefix(line, "#EXTINF:") {
					extinf = append(extinf, line)
				}
			}
			if len(extinf) != tt.wantSegs {
				t.Fatalf("segment count = %d, want %d:\n%s", len(extinf), tt.wantSegs, got)
			}
			if last := extinf[len(extinf)-1]; last != tt.wantLastEXTINF {
				t.Errorf("last segment = %q, want %q", last, tt.wantLastEXTINF)
			}

			for i := 0; i < tt.wantSegs; i++ {
				segLine := fmt.Sprintf("%s%s%d%s%s",
					baseURL,
					helpers.HLS_SEGMENT_FILENAME_PREFIX,
					i,
					helpers.HLS_SEGMENT_FILENAME_SUFFIX,
					querySuffix,
				)
				if !strings.Contains(got, segLine) {
					t.Errorf("expected segment line %q in playlist", segLine)
				}
			}
		})
	}
}

// An encoder that cannot promise IDR frames on forced keyframes (NVENC or QSV
// on a build without their forced-IDR option) must not have the playlist claim
// independence on its behalf: a native HLS player would seek straight into a
// segment that still references the previous GOP.
func TestGenerateVODPlaylistOmitsIndependentSegmentsWhenNotGuaranteed(t *testing.T) {
	baseURL := "/api/movies/1/hls/720p_3mbps/"
	querySuffix := buildHLSAssetQuerySuffix(hlsAssetQueryParams{AudioTrack: testIntPtr(0)})

	got := generateVODPlaylist(float64(helpers.HLS_SEGMENT_TIME_SEC)*2, 24, baseURL, querySuffix, false)

	if strings.Contains(got, "#EXT-X-INDEPENDENT-SEGMENTS") {
		t.Errorf("playlist must omit #EXT-X-INDEPENDENT-SEGMENTS, got:\n%s", got)
	}
	if !strings.HasPrefix(got, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:") {
		t.Errorf("playlist header is malformed without the tag, got:\n%s", got)
	}
	if !strings.Contains(got, "#EXT-X-ENDLIST") {
		t.Errorf("VOD playlist must still include #EXT-X-ENDLIST, got:\n%s", got)
	}
}
