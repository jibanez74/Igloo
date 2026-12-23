package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"

	"github.com/go-chi/chi/v5"
)

const (
	hlsTranscodeBusyRetryAfterSec = 5
	// A session that has not published its first segment is seconds away, so it
	// gets a shorter retry hint than a capacity refusal.
	hlsPlaylistRetryAfterSec    = 1
	hlsPlaybackSessionIDPattern = `^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`
	hlsSegmentWait              = 120 * time.Second
	// A segment landing just after a check waits a full interval on the startup
	// and post-seek path; the check is a stat or two on page-cached entries, so
	// tight polling is cheap.
	hlsSegmentPoll = 25 * time.Millisecond
	// Stats the init segment plus every awaited segment on each pass, so it
	// keeps a relaxed cadence.
	hlsRemuxPreflightPoll  = 250 * time.Millisecond
	hlsPlaylistContentType = "application/vnd.apple.mpegurl"
	// Suffix FFmpeg's hls muxer appends under -hls_flags temp_file, before the rename.
	hlsTempFileSuffix               = ".tmp"
	hlsEffectiveProfileHeader       = "X-Igloo-Effective-Profile"
	hlsActualStartHeader            = "X-Igloo-Actual-Start"
	hlsEffectiveAudioCodecHeader    = "X-Igloo-Effective-Audio-Codec"
	hlsEffectiveAudioChannelsHeader = "X-Igloo-Effective-Audio-Channels"
	hlsEffectiveAudioBitrateHeader  = "X-Igloo-Effective-Audio-Bitrate"
	// Tells the two 404s apart: "session gone" (rebase and keep playing) vs
	// "FFmpeg finished and never wrote this file" (end of media). Guessing from
	// the segment index is wrong both ways.
	hlsSegmentStatusHeader  = "X-Igloo-Segment"
	hlsSegmentStatusPastEnd = "past-end"
	// Marks a manifest request as a keepalive: it refreshes a session and never
	// creates one.
	hlsKeepaliveQueryParam = "keepalive"
	// How far past `start` the client begins to play.
	hlsPlayOffsetQueryParam = "play_offset"
)

// Copy-video manifests are read back from FFmpeg, so the first request waits
// for it to publish a segment, and one with a play position, from the session's
// start on, for the output to reach it. A variable so tests can shorten it.
var hlsLivePlaylistWait = 30 * time.Second

const hlsSessionNotFoundMessage = "session not found; request the manifest first"

var hlsPlaybackSessionIDRegexp = regexp.MustCompile(hlsPlaybackSessionIDPattern)

var errHLSSessionNotFound = errors.New("session not found")

type hlsMediaNotFoundError struct {
	Media mediaRef
}

func (e *hlsMediaNotFoundError) Error() string {
	return e.Media.notFoundMessage()
}

var errHLSPlaylistNotReady = errors.New("playlist not ready")

// Retrying the same offset cannot help (a session started past the end), so it
// is not-found, not busy.
var errHLSSessionEmpty = errors.New("no playable media at this position")

var errHLSSessionFailed = errors.New("transcoding stopped before publishing a playlist")

// Retryable: the client's retry reaches whichever process answers next.
var errHLSShuttingDown = errors.New("server is shutting down")

type hlsRequestParams struct {
	Media           mediaRef
	Profile         string
	AudioTrack      *int
	AudioProfile    *helpers.HLSAudioProfileRequest
	VideoCodecs     helpers.HLSVideoCodecs
	PlaybackSession string
	StartSec        int
	Reload          string
}

func (app *Application) HLSManifest(w http.ResponseWriter, r *http.Request) {
	app.serveHLSManifest(w, r, mediaKindMovie)
}

func (app *Application) EpisodeHLSManifest(w http.ResponseWriter, r *http.Request) {
	app.serveHLSManifest(w, r, mediaKindEpisode)
}

// Rebased sessions are session-local VOD playlists starting at segment_0; the
// web player converts seeks to session-relative time client-side.
func (app *Application) serveHLSManifest(w http.ResponseWriter, r *http.Request, kind mediaKind) {
	// First, so error answers are no-store too.
	w.Header().Set("Cache-Control", "no-store")

	userID := app.userIDFromRequest(r)

	params, ok := parseHLSParams(w, r, kind)
	if !ok {
		return
	}

	query := r.URL.Query()
	playOffsetSec := 0
	if query.Has(hlsPlayOffsetQueryParam) {
		offset, err := strconv.Atoi(query.Get(hlsPlayOffsetQueryParam))
		if err != nil || offset < 0 {
			helpers.ErrorJSON(w, errors.New("invalid play_offset"), http.StatusBadRequest)
			return
		}
		playOffsetSec = offset
	}

	// A keepalive must not recreate an evicted session; the 404 tells the
	// client to rebase.
	refreshOnly := query.Get(hlsKeepaliveQueryParam) == "1"
	getSession := app.GetOrCreateHLSSession
	if refreshOnly {
		getSession = app.RefreshHLSSession
	}
	session, key, err := getSession(r.Context(), params, userID)
	if err != nil {
		// Creation can park waiting for a transcode permit, so a client that
		// navigates away lands here. Only this request's own context decides:
		// answering a live client with nothing sends an empty 200.
		clientGone := r.Context().Err() != nil
		if clientGone {
			return
		}
		// A capacity refusal is the server working as designed, not an FFmpeg failure.
		evictedKeepalive := refreshOnly && errors.Is(err, errHLSSessionNotFound)
		atCapacity := isHLSCapacityError(err)
		superseded := errors.Is(err, errHLSWindowSuperseded)
		if atCapacity {
			app.Logger.Warn("hls session refused for capacity", "error", err, "media", params.Media.String())
		} else if superseded {
			app.Logger.Info("hls session start superseded by a newer request", "media", params.Media.String())
		} else if !evictedKeepalive {
			app.Logger.Error("hls session failed", "error", err, "media", params.Media.String())
		}
		writeHLSSessionError(w, err)
		return
	}

	baseURL := strings.TrimSuffix(r.URL.Path, helpers.HLS_PLAYLIST_FILENAME)
	effectiveStartSec := int(session.StartSec)
	querySuffix := buildHLSAssetQuerySuffix(hlsAssetQueryParams{
		AudioTrack:      params.AudioTrack,
		AudioProfile:    params.AudioProfile,
		VideoCodecs:     params.VideoCodecs,
		StartSec:        &effectiveStartSec,
		PlaybackSession: params.PlaybackSession,
		Reload:          params.Reload,
	})

	playlist, err := buildHLSPlaylistBody(r.Context(), session, sessionPlaylistDurationSec(session), baseURL, querySuffix)
	if err == nil {
		// The client places its first load from this manifest's actual-start header.
		session.awaitActualStart(r.Context(), hlsActualStartWait)

		hasPlayPosition := query.Has(hlsPlayOffsetQueryParam) && session.StartSec > 0 && session.CopyVideo && !refreshOnly
		if hasPlayPosition {
			playlist, err = awaitPlayPosition(r.Context(), session, playlist, float64(playOffsetSec), baseURL, querySuffix)
		}
	}
	clientGone := r.Context().Err() != nil
	if clientGone {
		return
	}
	if err != nil {
		// A session stopped mid-wait (seek, stop) is an ordinary race, not a
		// server fault.
		lostSession := errors.Is(err, errHLSSessionNotFound)
		if !lostSession {
			app.Logger.Error("hls playlist unavailable", "error", err, "media", params.Media.String())
		}
		writeHLSSessionError(w, err)
		return
	}

	refreshed := app.HLS.refresh(key, session)
	if !refreshed {
		helpers.ErrorJSON(w, errors.New("session not found; request the manifest again"), http.StatusNotFound)
		return
	}

	writeHLSPlaylistHeaders(w, session)
	_ = helpers.WriteBody(w, http.StatusOK, []byte(playlist))
}

// The effective profile can differ after a remux fallback. X-Igloo-Actual-Start,
// omitted while unknown, is StartSec, or for a positive copy-video start the
// measured landing capped at it.
func writeHLSPlaylistHeaders(w http.ResponseWriter, session *HLSSession) {
	w.Header().Set("Content-Type", hlsPlaylistContentType)
	if session.EffectiveProfile != "" {
		w.Header().Set(hlsEffectiveProfileHeader, session.EffectiveProfile)
	}

	actualStart := session.actualStartSec()
	if actualStart >= 0 {
		w.Header().Set(hlsActualStartHeader, strconv.FormatFloat(actualStart, 'f', 3, 64))
	}

	// Diagnostic only; the media stream stays the playback authority.
	audio := session.EffectiveAudioProfile
	if audio != nil {
		w.Header().Set(hlsEffectiveAudioCodecHeader, string(audio.Codec))
		if audio.Channels > 0 {
			w.Header().Set(hlsEffectiveAudioChannelsHeader, strconv.Itoa(audio.Channels))
		}
		if audio.Bitrate != "" {
			w.Header().Set(hlsEffectiveAudioBitrateHeader, audio.Bitrate)
		}
	}
}

func (app *Application) HLSSegment(w http.ResponseWriter, r *http.Request) {
	app.serveHLSSegment(w, r, mediaKindMovie)
}

func (app *Application) EpisodeHLSSegment(w http.ResponseWriter, r *http.Request) {
	app.serveHLSSegment(w, r, mediaKindEpisode)
}

func (app *Application) serveHLSSegment(w http.ResponseWriter, r *http.Request, kind mediaKind) {
	w.Header().Set("Cache-Control", "no-store")

	userID := app.userIDFromRequest(r)

	params, ok := parseHLSParams(w, r, kind)
	if !ok {
		return
	}

	filename := chi.URLParam(r, "filename")
	if !isAllowedHLSFilename(filename) {
		helpers.ErrorJSON(w, errors.New("invalid segment filename"), http.StatusBadRequest)
		return
	}

	session := app.HLS.personalAsset(HLSSessionKey(params, userID), params.Media, userID)
	if session == nil {
		helpers.ErrorJSON(w, errors.New(hlsSessionNotFoundMessage), http.StatusNotFound)
		return
	}

	serveReadyHLSSegment(w, r, session, filename)
}

// FFmpeg renames the playlist into place, so a read is never torn. A seek past
// the end exits cleanly with one empty `#EXTINF:0.000000` segment under
// `#EXT-X-TARGETDURATION:0`; that is rejected as nothing produced.
func readLiveHLSPlaylist(tempDir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME))
	if err != nil {
		return "", err
	}

	playlist := string(raw)
	if !hasPlayableSegment(playlist) {
		return "", errHLSPlaylistNotReady
	}
	return playlist, nil
}

// awaitPlayPosition waits until a copy-video session's output reaches where its
// client starts to play, and returns the playlist of that moment. A player
// cannot seek past the end of a live playlist: it started there, seconds early.
// Only a session that is starting is waited for: a player that plays already
// needs what there is.
func awaitPlayPosition(
	ctx context.Context,
	session *HLSSession,
	playlist string,
	playOffsetSec float64,
	baseURL string,
	querySuffix string,
) (string, error) {
	deadline := session.StartedAt.Add(hlsLivePlaylistWait)
	ticker := time.NewTicker(hlsSegmentPoll)
	defer ticker.Stop()

	for {
		// First, since a live playlist would be reloaded after its FFmpeg is gone.
		if session.stopped() {
			return "", errHLSSessionNotFound
		}
		exited, _ := session.exitStatus()
		if exited {
			return buildHLSPlaylistBody(ctx, session, sessionPlaylistDurationSec(session), baseURL, querySuffix)
		}
		waitedOut := !time.Now().Before(deadline)
		if waitedOut || reachesPlayPosition(session, playlist, playOffsetSec) {
			return playlist, nil
		}

		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
		livePlaylist, err := readLiveHLSPlaylist(session.TempDir)
		if err == nil {
			playlist = rewriteLivePlaylist(livePlaylist, baseURL, querySuffix)
		}
	}
}

// Past the position, the player needs media until it reloads the playlist, up
// to a target duration later.
func reachesPlayPosition(session *HLSSession, playlist string, playOffsetSec float64) bool {
	if session.measuringActualStart() {
		return false
	}

	landedSec := session.actualStartSec()
	if landedSec < 0 {
		landedSec = session.StartSec
	}
	output := parseHLSPublishedOutput(playlist)
	return output.totalSec >= session.StartSec-landedSec+playOffsetSec+output.longestSec
}

func hasPlayableSegment(playlist string) bool {
	for line := range strings.SplitSeq(playlist, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "#EXTINF:") {
			continue
		}

		value := strings.TrimPrefix(trimmed, "#EXTINF:")
		value = strings.TrimSuffix(strings.TrimSpace(value), ",")

		duration, parseErr := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if parseErr == nil && duration > 0 {
			return true
		}
	}
	return false
}

// Transcode sessions pin keyframes to the segment cadence, so a playlist
// synthesized from the duration is exact. Copy-video sessions split only on
// source keyframes, so their playlist is read back from FFmpeg and the request
// waits for the first segment.
//
// Neither is answered before FFmpeg produced something: a synthesized playlist
// for an encoder that died at startup would lead the client to an unrecoverable
// 500 on init.mp4.
func buildHLSPlaylistBody(
	ctx context.Context,
	session *HLSSession,
	durationSec float64,
	baseURL string,
	querySuffix string,
) (string, error) {
	if session == nil {
		return "", errHLSSessionNotFound
	}

	// On the cold-start and post-seek path, so poll as tightly as the segment handler.
	ticker := time.NewTicker(hlsSegmentPoll)
	defer ticker.Stop()

	deadline := time.Now().Add(hlsLivePlaylistWait)
	for {
		// onExit publishes FinalPlaylist before marking the session exited, so
		// reading the exit first closes the race with a session finishing here.
		exited, exitErr := session.exitStatus()
		finalPlaylist := session.currentFinalPlaylist()
		if finalPlaylist != "" {
			if !hasPlayableSegment(finalPlaylist) {
				return "", errHLSSessionEmpty
			}
			return rewritePlaylistURLs(finalPlaylist, baseURL, querySuffix), nil
		}

		// Checked before the live file, which outlives its process: an exit
		// here means nothing is publishable, and the live EVENT playlist would
		// be reloaded forever.
		if exited {
			// A stop Igloo asked for is a lost session, not a failed one:
			// clients rebase on a 404, but only retry a manifest 500.
			if session.stopped() {
				return "", errHLSSessionNotFound
			}
			if exitErr != nil {
				return "", fmt.Errorf("%w: %v", errHLSSessionFailed, exitErr)
			}
			return "", errHLSSessionEmpty
		}

		if session.CopyVideo {
			livePlaylist, readErr := readLiveHLSPlaylist(session.TempDir)
			if readErr == nil {
				return rewriteLivePlaylist(livePlaylist, baseURL, querySuffix), nil
			}
		} else {
			initReady := segmentReady(session, helpers.HLS_INIT_FILENAME)
			if initReady {
				return generateVODPlaylist(durationSec, session.SourceFrameRate, baseURL, querySuffix, session.IndependentSegments), nil
			}
		}

		if !time.Now().Before(deadline) {
			return "", errHLSPlaylistNotReady
		}

		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}

func serveReadyHLSSegment(w http.ResponseWriter, r *http.Request, session *HLSSession, filename string) {
	session.throttle.noteSegmentRequest(filename)

	filePath := filepath.Join(session.TempDir, filename)
	requestStart := time.Now()

	ticker := time.NewTicker(hlsSegmentPoll)
	defer ticker.Stop()

	deadline := time.Now().Add(hlsSegmentWait)
	for time.Now().Before(deadline) {
		_, failure := session.exitStatus()
		if errors.Is(failure, ffmpeg.ErrHLSAudioCompensation) {
			helpers.ErrorJSON(w, errors.New("transcoding stopped"), http.StatusInternalServerError)
			return
		}
		if segmentReady(session, filename) {
			file, openErr := os.Open(filePath)
			if openErr != nil {
				// A stop can remove the temp dir between the ready check and
				// the open.
				if session.stopped() {
					helpers.ErrorJSON(w, errors.New(hlsSessionNotFoundMessage), http.StatusNotFound)
					return
				}
				logHLSAssetServeError(session, filename, filePath, "open", openErr)
				helpers.ErrorJSON(w, errors.New(internalServerErrorMessage), http.StatusInternalServerError)
				return
			}

			info, statErr := file.Stat()
			if statErr != nil {
				_ = file.Close()
				logHLSAssetServeError(session, filename, filePath, "stat", statErr)
				helpers.ErrorJSON(w, errors.New(internalServerErrorMessage), http.StatusInternalServerError)
				return
			}

			logFirstHLSSegmentServed(session, filename, requestStart)
			serveOpenedHLSAsset(w, r, filename, file, info)
			return
		}

		exited, exitErr := session.exitStatus()
		if exited && !fileReady(filePath) {
			// Read after the missing file: the stop is marked before the temp
			// directory goes, so a file the stop removed is never reported as
			// an FFmpeg failure or end of media, neither of which clients
			// rebase on.
			stopped := session.stopped()
			if stopped {
				helpers.ErrorJSON(w, errors.New(hlsSessionNotFoundMessage), http.StatusNotFound)
			} else if exitErr != nil {
				helpers.ErrorJSON(w, errors.New("transcoding stopped"), http.StatusInternalServerError)
			} else {
				// A clean exit wrote every segment it ever will, so a missing
				// file is past the end. The synthesized playlist can list one
				// or two more than FFmpeg produces when audio outlasts video;
				// the client needs "end of stream", not the session-lost 404.
				w.Header().Set(hlsSegmentStatusHeader, hlsSegmentStatusPastEnd)
				helpers.ErrorJSON(w, errors.New("segment does not exist"), http.StatusNotFound)
			}
			return
		}

		select {
		case <-r.Context().Done():
			// The player abandoned the request (usually a seek); return so
			// scrubbing leaves no goroutines polling.
			return
		case <-ticker.C:
		}
	}

	w.Header().Set("Retry-After", strconv.Itoa(hlsPlaylistRetryAfterSec))
	helpers.ErrorJSON(w, errors.New("segment not ready"), http.StatusServiceUnavailable)
}

// Cleanup may unlink the temp directory concurrently; an open descriptor stays
// readable and preserves range and sendfile behavior.
func serveOpenedHLSAsset(w http.ResponseWriter, r *http.Request, filename string, file *os.File, info os.FileInfo) {
	defer file.Close()

	w.Header().Set("Content-Type", mp4ContentType)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, filename, info.ModTime(), file)
}

func logHLSAssetServeError(session *HLSSession, filename string, path string, operation string, err error) {
	if session == nil || session.Logger == nil {
		return
	}
	session.Logger.Error("failed to serve ready hls asset",
		"media", session.Media.String(),
		"filename", filename,
		"path", path,
		"operation", operation,
		"error", err,
	)
}

// ttfs_ms is from session start, request_wait_ms only this request's poll, so a
// slow encoder and a late client are distinguishable. Bare test sessions are
// skipped.
func logFirstHLSSegmentServed(session *HLSSession, filename string, requestStart time.Time) {
	if session.Logger == nil || session.StartedAt.IsZero() {
		return
	}

	session.FirstServeOnce.Do(func() {
		session.Logger.Info("hls first segment served",
			"session_dir", filepath.Base(session.TempDir),
			"media", session.Media.String(),
			"filename", filename,
			"ttfs_ms", time.Since(session.StartedAt).Milliseconds(),
			"request_wait_ms", time.Since(requestStart).Milliseconds(),
			"copy_video", session.CopyVideo,
			"effective_profile", session.EffectiveProfile,
		)
	})
}

func sessionPlaylistDurationSec(session *HLSSession) float64 {
	if session == nil {
		return 0
	}

	if session.StartSec <= 0 {
		return session.DurationSec
	}
	remaining := session.DurationSec - session.StartSec
	if remaining > 0 {
		return remaining
	}
	return 0
}

func isHLSCapacityError(err error) bool {
	var capacityErr *hlsTranscodeCapacityError
	var personalCapacityErr *hlsPersonalSessionCapacityError
	var storageErr *hlsStorageCapacityError
	return errors.As(err, &capacityErr) ||
		errors.As(err, &personalCapacityErr) ||
		errors.As(err, &storageErr) ||
		errors.Is(err, errHLSShuttingDown)
}

func writeHLSSessionError(w http.ResponseWriter, err error) {
	notFound, isNotFound := errors.AsType[*hlsMediaNotFoundError](err)
	if isNotFound {
		helpers.ErrorJSON(w, errors.New(notFound.Error()), http.StatusNotFound)
		return
	}

	if errors.Is(err, errWatchRoomDeleted) {
		helpers.ErrorJSON(w, errors.New("room not found"), http.StatusNotFound)
		return
	}

	if errors.Is(err, errHLSSessionNotFound) || errors.Is(err, errHLSSessionEmpty) {
		message := "HLS session not found"
		if errors.Is(err, errHLSSessionEmpty) {
			message = "no playable media at this position"
		}
		helpers.ErrorJSON(w, errors.New(message), http.StatusNotFound)
		return
	}

	if errors.Is(err, errHLSSessionFailed) {
		helpers.ErrorJSON(w, errors.New("failed to prepare HLS media"), http.StatusInternalServerError)
		return
	}

	invalidAudioErr, isInvalidAudio := errors.AsType[*hlsInvalidAudioSelectionError](err)
	if isInvalidAudio {
		helpers.ErrorJSON(w, errors.New(invalidAudioErr.PublicMessage), http.StatusBadRequest)
		return
	}

	_, isMediaMetadataError := errors.AsType[*hlsMediaMetadataError](err)
	if isMediaMetadataError {
		helpers.ErrorJSON(w, errors.New("stored media metadata is unusable"), http.StatusUnprocessableEntity)
		return
	}

	_, isAudioMetadataError := errors.AsType[*hlsAudioMetadataError](err)
	if isAudioMetadataError {
		helpers.ErrorJSON(w, errors.New("stored audio metadata is unusable for the requested profile"), http.StatusUnprocessableEntity)
		return
	}

	// A missing AC-3/E-AC-3 encoder is a non-retryable installation problem; it
	// must not share the retryable 503.
	_, isEncoderUnavailable := errors.AsType[*hlsAudioEncoderUnavailableError](err)
	if isEncoderUnavailable {
		helpers.ErrorJSON(w, errors.New("requested audio codec is unavailable on this server"), http.StatusInternalServerError)
		return
	}

	atCapacity := isHLSCapacityError(err)
	if atCapacity {
		w.Header().Set("Retry-After", strconv.Itoa(hlsTranscodeBusyRetryAfterSec))
		helpers.ErrorJSON(w, err, http.StatusServiceUnavailable)
		return
	}

	if errors.Is(err, errHLSPlaylistNotReady) {
		w.Header().Set("Retry-After", strconv.Itoa(hlsPlaylistRetryAfterSec))
		helpers.ErrorJSON(w, err, http.StatusServiceUnavailable)
		return
	}

	helpers.ErrorJSON(w, errors.New(internalServerErrorMessage), http.StatusInternalServerError)
}

func (app *Application) StopPersonalHLSSession(w http.ResponseWriter, r *http.Request) {
	app.stopPersonalHLSSession(w, r, mediaKindMovie)
}

func (app *Application) StopEpisodeHLSSession(w http.ResponseWriter, r *http.Request) {
	app.stopPersonalHLSSession(w, r, mediaKindEpisode)
}

func (app *Application) stopPersonalHLSSession(w http.ResponseWriter, r *http.Request, kind mediaKind) {
	w.Header().Set("Cache-Control", "no-store")

	userID := app.userIDFromRequest(r)

	media, err := parseMediaID(chi.URLParam(r, "id"), kind)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}

	playbackSession := strings.TrimSpace(r.URL.Query().Get("playback_session"))
	if !hlsPlaybackSessionIDRegexp.MatchString(playbackSession) {
		helpers.ErrorJSON(w, errors.New("invalid playback_session"), http.StatusBadRequest)
		return
	}

	app.HLS.stopPlayback(hlsPlaybackWindow{ownerUserID: userID, media: media, playbackSession: playbackSession})
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{})
}

func parseHLSParams(w http.ResponseWriter, r *http.Request, kind mediaKind) (hlsRequestParams, bool) {
	var params hlsRequestParams
	media, err := parseMediaID(chi.URLParam(r, "id"), kind)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return params, false
	}
	params.Media = media

	profile := chi.URLParam(r, "profile")
	if !helpers.IsAllowedHLSProfile(profile) {
		helpers.ErrorJSON(w, errors.New("invalid quality profile"), http.StatusBadRequest)
		return params, false
	}
	params.Profile = profile

	query := r.URL.Query()
	playbackSession := strings.TrimSpace(query.Get("playback_session"))
	if !hlsPlaybackSessionIDRegexp.MatchString(playbackSession) {
		helpers.ErrorJSON(w, errors.New("invalid playback_session"), http.StatusBadRequest)
		return params, false
	}
	params.PlaybackSession = playbackSession

	startRaw := strings.TrimSpace(query.Get("start"))
	if startRaw == "" {
		helpers.ErrorJSON(w, errors.New("start parameter is required"), http.StatusBadRequest)
		return params, false
	}
	startSec, err := strconv.Atoi(startRaw)
	if err != nil || startSec < 0 {
		helpers.ErrorJSON(w, errors.New("invalid start parameter"), http.StatusBadRequest)
		return params, false
	}
	params.StartSec = startSec

	q := strings.TrimSpace(query.Get("audio_track"))
	if q != "" {
		audioTrack, err := strconv.Atoi(q)
		if err != nil || audioTrack < 0 {
			helpers.ErrorJSON(w, errors.New("invalid audio_track"), http.StatusBadRequest)
			return params, false
		}
		params.AudioTrack = &audioTrack
	}

	// Both absent is legacy mode, both present an explicit profile, one alone
	// an error. An invalid pair must never silently fall back to legacy.
	hasAudioCodec := query.Has("audio_codec")
	hasAudioChannels := query.Has("audio_channels")
	if hasAudioCodec != hasAudioChannels {
		helpers.ErrorJSON(w, errors.New("audio_codec and audio_channels must be provided together"), http.StatusBadRequest)
		return params, false
	}
	if hasAudioCodec {
		audioCodec, ok := helpers.ParseHLSAudioCodec(query.Get("audio_codec"))
		if !ok {
			helpers.ErrorJSON(w, errors.New("invalid audio_codec"), http.StatusBadRequest)
			return params, false
		}
		audioChannels, err := strconv.Atoi(strings.TrimSpace(query.Get("audio_channels")))
		if err != nil || !helpers.IsAllowedHLSAudioMaxChannels(audioChannels) {
			helpers.ErrorJSON(w, errors.New("invalid audio_channels"), http.StatusBadRequest)
			return params, false
		}
		params.AudioProfile = &helpers.HLSAudioProfileRequest{
			Codec:       audioCodec,
			MaxChannels: audioChannels,
		}
	}

	// Like the audio pair, an invalid value is an error rather than a silent transcode.
	hasVideoCodecs := query.Has("video_codecs")
	if hasVideoCodecs {
		videoCodecs, ok := helpers.ParseHLSVideoCodecs(query.Get("video_codecs"))
		if !ok {
			helpers.ErrorJSON(w, errors.New("invalid video_codecs"), http.StatusBadRequest)
			return params, false
		}
		params.VideoCodecs = videoCodecs
	}

	params.Reload = strings.TrimSpace(query.Get("reload"))
	return params, true
}

func fileReady(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.Size() > 0
}

// With -hls_flags temp_file, segments are written to .tmp and renamed on close,
// so an existing non-empty final name is complete. init.mp4 is the one file the
// muxer opens under its final name (verified by strace), so it is gated on
// either segment_0 name existing: the muxer opens segment_0's .tmp only after
// closing init.
func segmentReady(session *HLSSession, filename string) bool {
	dir := session.TempDir

	if filename == helpers.HLS_INIT_FILENAME {
		if !fileReady(filepath.Join(dir, filename)) {
			return false
		}
		segmentZero := filepath.Join(dir, hlsSegmentFilename(0))
		if fileExists(segmentZero) || fileExists(segmentZero+hlsTempFileSuffix) {
			return true
		}
		// A session that died right after init.mp4 never opens segment_0, but
		// nothing can be appended to a dead session's output.
		exited, _ := session.exitStatus()
		return exited
	}
	return fileReady(filepath.Join(dir, filename))
}

// Presence at any size: the segment_0 evidence must count a .tmp the muxer
// opened but has not written, which fileReady's size check misses.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isAllowedHLSFilename(name string) bool {
	if name == helpers.HLS_INIT_FILENAME {
		return true
	}

	_, isSegment := hlsSegmentIndex(name)
	return isSegment
}
