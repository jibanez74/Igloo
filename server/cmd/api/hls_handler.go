package main

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"igloo/cmd/internal/helpers"

	"github.com/go-chi/chi/v5"
)

const (
	hlsTranscodeBusyRetryAfterSec = 5
	// A session that has not published its first segment is seconds away, so it
	// gets a shorter retry hint than a capacity refusal.
	hlsPlaylistRetryAfterSec = 1
	hlsSegmentWait           = 120 * time.Second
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
		} else if errors.Is(err, errPlaybackFileChanged) {
			app.Logger.Info("playback stopped: its file was changed", "media", params.Media.String())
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

		hasPlayPosition := query.Has(hlsPlayOffsetQueryParam) && session.CopyVideo && !refreshOnly
		if hasPlayPosition {
			playlist, err = awaitPlayPosition(r.Context(), session, playlist, func() float64 { return float64(playOffsetSec) }, baseURL, querySuffix)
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
