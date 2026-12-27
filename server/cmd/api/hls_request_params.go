package main

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"igloo/cmd/internal/helpers"

	"github.com/go-chi/chi/v5"
)

const hlsPlaybackSessionIDPattern = `^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`

var hlsPlaybackSessionIDRegexp = regexp.MustCompile(hlsPlaybackSessionIDPattern)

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
