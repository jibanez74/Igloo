package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestParseHLSParams(t *testing.T) {
	const validQuery = "playback_session=" + testPlaybackSessionID + "&start=40"

	router := chi.NewRouter()
	router.Get("/api/movies/{id}/hls/{profile}/playlist.m3u8", func(w http.ResponseWriter, r *http.Request) {
		params, ok := parseHLSParams(w, r, mediaKindMovie)
		if !ok {
			return
		}
		audioTrack := "none"
		if params.AudioTrack != nil {
			audioTrack = strconv.Itoa(*params.AudioTrack)
		}
		fmt.Fprintf(w, "%d|%s|%s|%d|%s|%s|%s",
			params.Media.ID, params.Profile, params.PlaybackSession, params.StartSec, audioTrack, params.Reload,
			hlsAudioModeKey(params.AudioProfile))
		if params.VideoCodecs.HEVC {
			fmt.Fprint(w, "|hevc")
		}
	})

	tests := []struct {
		name       string
		target     string
		wantStatus int
		wantBody   string
	}{
		{
			name:       "accepts a full request",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_track=2&reload=9",
			wantStatus: http.StatusOK,
			wantBody:   "7|720p_3mbps|" + testPlaybackSessionID + "|40|2|9|legacy",
		},
		{
			// An absent audio_track stays nil so the cache key can distinguish
			// "no audio selected" from track 0.
			name:       "omitted audio_track stays unset",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery,
			wantStatus: http.StatusOK,
			wantBody:   "7|720p_3mbps|" + testPlaybackSessionID + "|40|none||legacy",
		},
		{
			name:       "parses explicit ac3 stereo",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=ac3&audio_channels=2",
			wantStatus: http.StatusOK,
			wantBody:   "7|720p_3mbps|" + testPlaybackSessionID + "|40|none||explicit:ac3:2",
		},
		{
			name:       "parses explicit ac3 surround",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=ac3&audio_channels=6",
			wantStatus: http.StatusOK,
			wantBody:   "7|720p_3mbps|" + testPlaybackSessionID + "|40|none||explicit:ac3:6",
		},
		{
			name:       "parses explicit eac3 stereo",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=eac3&audio_channels=2",
			wantStatus: http.StatusOK,
			wantBody:   "7|720p_3mbps|" + testPlaybackSessionID + "|40|none||explicit:eac3:2",
		},
		{
			name:       "parses explicit eac3 surround",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=eac3&audio_channels=6",
			wantStatus: http.StatusOK,
			wantBody:   "7|720p_3mbps|" + testPlaybackSessionID + "|40|none||explicit:eac3:6",
		},
		{
			// AAC output is legacy-only behavior; it is never a valid explicit
			// request.
			name:       "rejects aac as an explicit codec",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=aac&audio_channels=2",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_codec",
		},
		{
			name:       "rejects audio_codec without audio_channels",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=ac3",
			wantStatus: http.StatusBadRequest,
			wantBody:   "audio_codec and audio_channels must be provided together",
		},
		{
			name:       "rejects audio_channels without audio_codec",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_channels=6",
			wantStatus: http.StatusBadRequest,
			wantBody:   "audio_codec and audio_channels must be provided together",
		},
		{
			name:       "rejects an unknown audio_codec",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=opus&audio_channels=6",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_codec",
		},
		{
			// An empty explicit value is present but invalid; it must not be
			// silently normalized to legacy mode.
			name:       "rejects an empty audio_codec",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=&audio_channels=6",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_codec",
		},
		{
			name:       "rejects a non-numeric audio_channels",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=ac3&audio_channels=six",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_channels",
		},
		{
			name:       "rejects an unsupported audio_channels count",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=ac3&audio_channels=8",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_channels",
		},
		{
			name:       "parses video_codecs",
			target:     "/api/movies/7/hls/remux/playlist.m3u8?" + validQuery + "&video_codecs=hevc",
			wantStatus: http.StatusOK,
			wantBody:   "7|remux|" + testPlaybackSessionID + "|40|none||legacy|hevc",
		},
		{
			// H.264 is implied; naming it is as invalid as any unknown codec.
			name:       "rejects h264 in video_codecs",
			target:     "/api/movies/7/hls/remux/playlist.m3u8?" + validQuery + "&video_codecs=h264",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid video_codecs",
		},
		{
			name:       "rejects an empty video_codecs",
			target:     "/api/movies/7/hls/remux/playlist.m3u8?" + validQuery + "&video_codecs=",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid video_codecs",
		},
		{
			name:       "rejects a non-numeric movie id",
			target:     "/api/movies/abc/hls/720p_3mbps/playlist.m3u8?" + validQuery,
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid movie id",
		},
		{
			name:       "rejects a zero movie id",
			target:     "/api/movies/0/hls/720p_3mbps/playlist.m3u8?" + validQuery,
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid movie id",
		},
		{
			name:       "rejects an unknown quality profile",
			target:     "/api/movies/7/hls/junk/playlist.m3u8?" + validQuery,
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid quality profile",
		},
		{
			name:       "rejects a missing playback_session",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?start=40",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid playback_session",
		},
		{
			name:       "rejects a playback_session that is not a UUID",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?playback_session=not-a-uuid&start=40",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid playback_session",
		},
		{
			// start keys the session cache, so an absent one would silently
			// collapse every seek window onto the same session.
			name:       "rejects a missing start",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?playback_session=" + testPlaybackSessionID,
			wantStatus: http.StatusBadRequest,
			wantBody:   "start parameter is required",
		},
		{
			name:       "rejects a negative start",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?playback_session=" + testPlaybackSessionID + "&start=-1",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid start parameter",
		},
		{
			name:       "rejects a non-numeric start",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?playback_session=" + testPlaybackSessionID + "&start=abc",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid start parameter",
		},
		{
			name:       "rejects a negative audio_track",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_track=-1",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_track",
		},
		{
			name:       "rejects a non-numeric audio_track",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_track=x",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_track",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, tt.target, nil))

			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, tt.wantStatus, recorder.Body.String())
			}
			if !strings.Contains(recorder.Body.String(), tt.wantBody) {
				t.Fatalf("body = %s, want it to contain %q", recorder.Body.String(), tt.wantBody)
			}
		})
	}
}
