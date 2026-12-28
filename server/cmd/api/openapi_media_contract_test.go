package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

func TestMediaResponsesConformToOpenAPI(t *testing.T) {
	app := setupSessionTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	payload := []byte("0123456789abcdef")
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "poster.png")
	err := os.WriteFile(mediaPath, payload, 0o600)
	must.NoErr(t, err)
	modTime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	err = os.Chtimes(mediaPath, modTime, modTime)
	must.NoErr(t, err)
	_, err = app.DB.Exec(`UPDATE movies SET file_path = ?, file_name = 'movie.mp4', container = 'mp4', mime_type = 'video/mp4' WHERE id = ?`, mediaPath, movieID)
	must.NoErr(t, err)
	episode := seedPlaybackEpisodeAt(t, app, mediaPath, "mp4")
	track := seedStreamTestTrack(t, app, sql.NullInt64{}, "audio/flac", payload)
	aiffTrack := seedStreamTestTrack(t, app, sql.NullInt64{}, "audio/aiff", []byte(testAIFF))
	for _, path := range []string{track.FilePath, aiffTrack.FilePath} {
		err = os.Chtimes(path, modTime, modTime)
		must.NoErr(t, err)
	}
	app.SetSettings(&database.Setting{StaticDir: dir})
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	hlsRoom := createTestRoomWithMode(t, app, ownerID, movieID, helpers.HLS_PROFILE_720P_3MBPS)
	addMembersToRoom(t, app, hlsRoom.ID, ownerID)
	for _, name := range []string{"init.mp4", "segment_0.m4s"} {
		path := filepath.Join(dir, name)
		err = os.WriteFile(path, payload, 0o600)
		must.NoErr(t, err)
		err = os.Chtimes(path, modTime, modTime)
		must.NoErr(t, err)
	}
	audioTrack := 0
	personalKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, ownerID)
	app.HLS.sessions.SetDefault(personalKey, &HLSSession{Media: movieRef(movieID), FileID: movieID, OwnerUserID: ownerID, PlaybackSession: testPlaybackSessionID, TempDir: dir, EffectiveProfile: helpers.HLS_PROFILE_720P_3MBPS})
	app.HLS.sessions.SetDefault(roomHLSSessionKey(hlsRoom.ID, 0), &HLSSession{Media: movieRef(movieID), FileID: movieID, TempDir: dir, EffectiveProfile: helpers.HLS_PROFILE_720P_3MBPS})
	episodeKey := HLSSessionKey(hlsRequestParams{Media: episodeRef(episode.Episode1), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, ownerID)
	app.HLS.sessions.SetDefault(episodeKey, &HLSSession{Media: episodeRef(episode.Episode1), FileID: episode.FileID, OwnerUserID: ownerID, PlaybackSession: testPlaybackSessionID, TempDir: dir, EffectiveProfile: helpers.HLS_PROFILE_720P_3MBPS})
	hevc := helpers.HLSVideoCodecs{HEVC: true}
	hevcMovieKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, VideoCodecs: hevc, PlaybackSession: testPlaybackSessionID}, ownerID)
	app.HLS.sessions.SetDefault(hevcMovieKey, &HLSSession{Media: movieRef(movieID), FileID: movieID, OwnerUserID: ownerID, PlaybackSession: testPlaybackSessionID, TempDir: dir, CopyVideo: true, EffectiveProfile: helpers.HLS_PROFILE_REMUX})
	hevcEpisodeKey := HLSSessionKey(hlsRequestParams{Media: episodeRef(episode.Episode1), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, VideoCodecs: hevc, PlaybackSession: testPlaybackSessionID}, ownerID)
	app.HLS.sessions.SetDefault(hevcEpisodeKey, &HLSSession{Media: episodeRef(episode.Episode1), FileID: episode.FileID, OwnerUserID: ownerID, PlaybackSession: testPlaybackSessionID, TempDir: dir, CopyVideo: true, EffectiveProfile: helpers.HLS_PROFILE_REMUX})
	app.InitRouter()
	cookie := newAuthSessionCookie(t, app, ownerID)
	server := httptest.NewServer(app.Router)
	defer server.Close()

	// Use the HTTP server so HEAD error bodies are suppressed at the real wire boundary.
	exchange := func(t *testing.T, method, path string, headers http.Header) (*http.Request, *httptest.ResponseRecorder) {
		t.Helper()
		request, requestErr := http.NewRequest(method, server.URL+path, nil)
		must.NoErr(t, requestErr)
		request.AddCookie(cookie)
		for name, values := range headers {
			request.Header[name] = values
		}
		response, responseErr := server.Client().Do(request)
		must.NoErr(t, responseErr)
		defer response.Body.Close()
		recorder := httptest.NewRecorder()
		for name, values := range response.Header {
			recorder.Header()[name] = values
		}
		recorder.WriteHeader(response.StatusCode)
		_, copyErr := io.Copy(recorder.Body, response.Body)
		must.NoErr(t, copyErr)
		// The contract uses a relative, same-origin server URL.
		request.URL.Scheme = ""
		request.URL.Host = ""
		return request, recorder
	}
	type mediaEndpoint struct {
		operation, path, contentType string
		etag, head                   bool
	}
	endpoints := []mediaEndpoint{
		{"streamMovie", fmt.Sprintf("/api/movies/%d/stream", movieID), "video/mp4", true, true},
		{"streamEpisode", fmt.Sprintf("/api/shows/episodes/%d/stream", episode.Episode1), "video/mp4", true, true},
		{"streamEpisode", fmt.Sprintf("/api/shows/episodes/%d/stream", episode.Episode2), "video/mp4", true, true},
		{"streamTrack", fmt.Sprintf("/api/music/tracks/%d/stream", track.ID), "audio/flac", true, true},
		{"streamTrack", fmt.Sprintf("/api/music/tracks/%d/stream?format=wav", aiffTrack.ID), "audio/wav", true, true},
		{"streamWatchRoomMovie", fmt.Sprintf("/api/watch-rooms/%d/stream", room.ID), "video/mp4", true, true},
		{"serveStaticFiles", "/api/static/poster.png", "image/png", false, false},
	}
	for _, filename := range []string{"init.mp4", "segment_0.m4s"} {
		endpoints = append(endpoints, mediaEndpoint{
			"hlsSegment", fmt.Sprintf("/api/movies/%d/hls/%s/%s?audio_track=0&playback_session=%s&start=0", movieID, helpers.HLS_PROFILE_720P_3MBPS, filename, testPlaybackSessionID), "video/mp4", false, false,
		}, mediaEndpoint{
			"watchRoomHLSSegment", fmt.Sprintf("/api/watch-rooms/%d/hls/%s?audio_track=0", hlsRoom.ID, filename), "video/mp4", false, false,
		}, mediaEndpoint{
			"episodeHlsSegment", fmt.Sprintf("/api/shows/episodes/%d/hls/%s/%s?audio_track=0&playback_session=%s&start=0", episode.Episode1, helpers.HLS_PROFILE_720P_3MBPS, filename, testPlaybackSessionID), "video/mp4", false, false,
		}, mediaEndpoint{
			"hlsSegment", fmt.Sprintf("/api/movies/%d/hls/%s/%s?audio_track=0&playback_session=%s&start=0&video_codecs=hevc", movieID, helpers.HLS_PROFILE_REMUX, filename, testPlaybackSessionID), "video/mp4", false, false,
		}, mediaEndpoint{
			"episodeHlsSegment", fmt.Sprintf("/api/shows/episodes/%d/hls/%s/%s?audio_track=0&playback_session=%s&start=0&video_codecs=hevc", episode.Episode1, helpers.HLS_PROFILE_REMUX, filename, testPlaybackSessionID), "video/mp4", false, false,
		})
	}
	for _, endpoint := range endpoints {
		t.Run(endpoint.operation+"/"+strings.TrimPrefix(endpoint.path, "/api/"), func(t *testing.T) {
			payload, lastModified := payload, modTime.Format(http.TimeFormat)
			isWAV := endpoint.contentType == "audio/wav"
			if isWAV {
				payload, lastModified = []byte(testAIFFAsWAV), ""
			}
			start := string(payload[:4])
			request, full := exchange(t, http.MethodGet, endpoint.path, nil)
			must.Status(t, full, http.StatusOK)
			if full.Header().Get("Content-Type") != endpoint.contentType || !bytes.Equal(full.Body.Bytes(), payload) {
				t.Fatalf("unexpected file response: %v %q", full.Header(), full.Body.String())
			}
			if full.Header().Get("Last-Modified") != lastModified {
				t.Fatalf("Last-Modified = %q", full.Header().Get("Last-Modified"))
			}
			etag := full.Header().Get("ETag")
			if (etag != "") != endpoint.etag {
				t.Fatalf("ETag = %q, expected present = %v", etag, endpoint.etag)
			}
			assertOpenAPIExchange(t, endpoint.operation, request, full)
			type mediaCase struct {
				name    string
				headers http.Header
				status  int
				body    string
			}
			cases := []mediaCase{
				{"single range", http.Header{"Range": {"bytes=0-3"}}, 206, start},
				{"multipart", http.Header{"Range": {"bytes=0-1,4-5"}}, 206, ""},
				{"none match wildcard", http.Header{"If-None-Match": {"*"}}, 304, ""},
				{"match fails", http.Header{"If-Match": {`"different"`}}, 412, ""},
				{"if range stale", http.Header{"Range": {"bytes=0-3"}, "If-Range": {`"different"`}}, 200, string(payload)},
				{"malformed range", http.Header{"Range": {"bytes=wat"}}, 416, "invalid range\n"},
				{"unsatisfiable range", http.Header{"Range": {"bytes=100-"}}, 416, "invalid range: failed to overlap\n"},
			}
			modifiedSince := http.Header{"If-Modified-Since": {modTime.Format(http.TimeFormat)}}
			unmodifiedSince := http.Header{"If-Unmodified-Since": {modTime.Add(-time.Hour).Format(http.TimeFormat)}}
			rangeByDate := http.Header{"Range": {"bytes=0-3"}, "If-Range": {modTime.Format(http.TimeFormat)}}
			if isWAV {
				cases = append(cases, mediaCase{"modified since", modifiedSince, 200, string(payload)}, mediaCase{"unmodified since", unmodifiedSince, 200, string(payload)}, mediaCase{"if range date", rangeByDate, 200, string(payload)}, mediaCase{"range of samples", http.Header{"Range": {"bytes=45-47"}}, 206, string(payload[45:])})
			} else {
				cases = append(cases, mediaCase{"modified since", modifiedSince, 304, ""}, mediaCase{"if range date", rangeByDate, 206, start}, mediaCase{"unmodified since fails", unmodifiedSince, 412, ""})
			}
			if endpoint.etag {
				cases = append(cases, mediaCase{"etag revalidation", http.Header{"If-None-Match": {etag}}, 304, ""}, mediaCase{"if range etag", http.Header{"Range": {"bytes=0-3"}, "If-Range": {etag}}, 206, start})
			}
			methods := []string{http.MethodGet}
			if endpoint.head {
				methods = append(methods, http.MethodHead)
			}
			for _, method := range methods {
				for _, tc := range cases {
					t.Run(method+"/"+tc.name, func(t *testing.T) {
						request, response := exchange(t, method, endpoint.path, tc.headers)
						if response.Code != tc.status {
							t.Fatalf("status = %d, want %d: %s", response.Code, tc.status, response.Body.String())
						}
						operation := endpoint.operation
						if method == http.MethodHead {
							operation += "Head"
							if response.Body.Len() != 0 {
								t.Fatal("HEAD returned a body")
							}
						} else if tc.name == "multipart" {
							mediaType, params, parseErr := mime.ParseMediaType(response.Header().Get("Content-Type"))
							if parseErr != nil || mediaType != "multipart/byteranges" {
								t.Fatalf("multipart Content-Type = %q: %v", mediaType, parseErr)
							}
							if response.Header().Get("Content-Range") != "" {
								t.Fatal("multipart response has top-level Content-Range")
							}
							reader := multipart.NewReader(bytes.NewReader(response.Body.Bytes()), params["boundary"])
							for index, want := range []string{string(payload[:2]), string(payload[4:6])} {
								part, partErr := reader.NextPart()
								must.NoErr(t, partErr)
								data, readErr := io.ReadAll(part)
								must.NoErr(t, readErr)
								wantRange := fmt.Sprintf("bytes %d-%d/%d", index*4, index*4+1, len(payload))
								if string(data) != want || part.Header.Get("Content-Type") != endpoint.contentType || part.Header.Get("Content-Range") != wantRange {
									t.Fatalf("unexpected range part: %v %q", part.Header, data)
								}
							}
							_, partErr := reader.NextPart()
							if partErr != io.EOF {
								t.Fatalf("unexpected extra part: %v", partErr)
							}
						} else if response.Body.String() != tc.body {
							t.Fatalf("body = %q, want %q", response.Body.String(), tc.body)
						}
						if tc.status == 416 {
							if response.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
								t.Fatal("range error is not plain text")
							}
							wantRange := ""
							if tc.name == "unsatisfiable range" {
								wantRange = fmt.Sprintf("bytes */%d", len(payload))
							}
							if response.Header().Get("Content-Range") != wantRange {
								t.Fatalf("Content-Range = %q", response.Header().Get("Content-Range"))
							}
						}
						assertOpenAPIExchange(t, operation, request, response)
					})
				}
				if method == http.MethodHead {
					request, response := exchange(t, method, endpoint.path, nil)
					if response.Code != 200 || response.Body.Len() != 0 || response.Header().Get("Content-Length") != strconv.Itoa(len(payload)) {
						t.Fatalf("HEAD response = %d %v %q", response.Code, response.Header(), response.Body.String())
					}
					assertOpenAPIExchange(t, endpoint.operation+"Head", request, response)
					request, response = exchange(t, method, endpoint.path, http.Header{"Authorization": {"Bearer igd_invalid"}})
					if response.Code != 401 || response.Body.Len() != 0 || response.Header().Get("Content-Type") != "application/json" {
						t.Fatalf("HEAD error = %d %v %q", response.Code, response.Header(), response.Body.String())
					}
					assertOpenAPIExchange(t, endpoint.operation+"Head", request, response)
				}
			}
		})
	}
}

func TestNonJSONRoutesMiddlewareErrorsConformToOpenAPI(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()
	endpoints := []struct{ path, operation string }{
		{"/api/static/poster.png", "serveStaticFiles"},
		{"/api/tmdb/images/w500/poster.jpg", "proxyTmdbImage"},
		{"/api/youtube/thumbnails/video", "proxyYouTubeThumbnail"},
		{"/api/movies/1/stream", "streamMovie"},
		{"/api/music/tracks/1/stream", "streamTrack"},
		{"/api/movies/1/subtitles/0/web.vtt", "subtitleWebVTT"},
		{"/api/movies/1/subtitles/0/stream.mkv", "subtitleStream"},
		{"/api/movies/1/hls/720p_3mbps/playlist.m3u8?start=0&playback_session=" + testPlaybackSessionID, "hlsManifest"},
		{"/api/movies/1/hls/720p_3mbps/init.mp4?start=0&playback_session=" + testPlaybackSessionID, "hlsSegment"},
		{"/api/shows/episodes/1/stream", "streamEpisode"},
		{"/api/shows/episodes/1/subtitles/0/web.vtt", "episodeSubtitleWebVTT"},
		{"/api/shows/episodes/1/subtitles/0/stream.mkv", "episodeSubtitleStream"},
		{"/api/shows/episodes/1/hls/720p_3mbps/playlist.m3u8?start=0&playback_session=" + testPlaybackSessionID, "episodeHlsManifest"},
		{"/api/shows/episodes/1/hls/720p_3mbps/init.mp4?start=0&playback_session=" + testPlaybackSessionID, "episodeHlsSegment"},
		{"/api/watch-rooms/1/stream", "streamWatchRoomMovie"},
		{"/api/watch-rooms/1/hls/playlist.m3u8", "watchRoomHLSManifest"},
		{"/api/watch-rooms/1/hls/init.mp4", "watchRoomHLSSegment"},
		{"/api/watch-rooms/1/ws", "watchRoomWebSocket"},
	}
	for _, status := range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
		if status == http.StatusInternalServerError {
			err := app.DB.Close()
			must.NoErr(t, err)
		}
		for _, endpoint := range endpoints {
			t.Run(fmt.Sprintf("%s/%d", endpoint.operation, status), func(t *testing.T) {
				request := httptest.NewRequest(http.MethodGet, endpoint.path, nil)
				request.Header.Set("Authorization", "Bearer igd_invalid")
				response := httptest.NewRecorder()
				app.Router.ServeHTTP(response, request)
				if response.Code != status || response.Header().Get("Content-Type") != "application/json" {
					t.Fatalf("response = %d %v %s", response.Code, response.Header(), response.Body.String())
				}
				if strings.Contains(endpoint.path, "/hls/") && response.Header().Get("Cache-Control") != "" {
					t.Fatalf("middleware failure unexpectedly has handler cache policy: %v", response.Header())
				}
				assertOpenAPIExchange(t, endpoint.operation, request, response)
			})
		}
	}
}
