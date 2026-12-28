package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

const watchRoomPlaybackModeDirect = "direct"

type watchRoomSettingsRequest struct {
	Mode          string `json:"mode"`
	AudioTrack    int64  `json:"audio_track"`
	SubtitleTrack *int64 `json:"subtitle_track"`
}

func (req watchRoomSettingsRequest) validate() error {
	if req.Mode == "" {
		return errors.New("mode is required")
	}
	if !isValidPlaybackMode(req.Mode) {
		return errors.New("invalid playback mode")
	}
	if req.AudioTrack < 0 {
		return errors.New("audio_track must be non-negative")
	}
	if req.SubtitleTrack != nil && *req.SubtitleTrack < 0 {
		return errors.New("subtitle_track must be non-negative")
	}
	return nil
}

// What a room plays, and the pins that tell a later rescan of another file apart.
type watchRoomSettings struct {
	database.UpdateWatchRoomSettingsParams
	audioStreams []database.AudioStream
}

func isValidPlaybackMode(mode string) bool {
	if mode == watchRoomPlaybackModeDirect {
		return true
	}
	return helpers.IsAllowedHLSProfile(mode)
}

// Refuses on ambiguity, not absence. Mirrors directPlayAudioSelectionEligible in
// web/src/lib/playback.ts: keep the two in sync.
func directPlayAudioSelectionUnambiguous(audioStreams []database.AudioStream) bool {
	if len(audioStreams) <= 1 {
		return true
	}

	defaultCount := 0
	for _, stream := range audioStreams {
		if stream.IsDefault {
			defaultCount++
		}
	}
	if defaultCount == 0 {
		// No flags at all: browsers follow container order, so the first stream plays.
		return true
	}
	return defaultCount == 1 && audioStreams[0].IsDefault
}

// Answers the request itself when the movie cannot play that way.
func (app *Application) resolveWatchRoomSettings(w http.ResponseWriter, r *http.Request, movie database.Movie, req watchRoomSettingsRequest) (watchRoomSettings, bool) {
	// audio_track is an ordinal into the movie's audio streams: validate it, or
	// playback fails on the first manifest after members were invited.
	audioStreams, err := app.Queries.GetAudioStreamsByMovieID(r.Context(), movie.ID)
	if err != nil {
		app.serverError(w, err, "failed to load audio streams for watch room", internalServerErrorMessage,
			"movie_id", movie.ID)
		return watchRoomSettings{}, false
	}

	movieHasAudio := len(audioStreams) > 0
	if !movieHasAudio && req.AudioTrack != 0 {
		helpers.ErrorJSON(w, errors.New("audio_track is not valid for a movie without audio"), http.StatusBadRequest)
		return watchRoomSettings{}, false
	}

	audioTrackOutOfRange := movieHasAudio && req.AudioTrack >= int64(len(audioStreams))
	if audioTrackOutOfRange {
		helpers.ErrorJSON(w, fmt.Errorf("audio track %d out of range (0-%d)", req.AudioTrack, len(audioStreams)-1), http.StatusBadRequest)
		return watchRoomSettings{}, false
	}

	var subtitleStreams []database.Subtitle
	if req.SubtitleTrack != nil {
		subtitleStreams, err = app.Queries.GetSubtitlesByMovieID(r.Context(), movie.ID)
		if err != nil {
			app.serverError(w, err, "failed to load subtitles for watch room", internalServerErrorMessage,
				"movie_id", movie.ID)
			return watchRoomSettings{}, false
		}
		if len(subtitleStreams) == 0 {
			helpers.ErrorJSON(w, errors.New("subtitle_track is not valid for a movie without subtitles"), http.StatusBadRequest)
			return watchRoomSettings{}, false
		}
		if *req.SubtitleTrack >= int64(len(subtitleStreams)) {
			helpers.ErrorJSON(w, fmt.Errorf("subtitle track %d out of range (0-%d)", *req.SubtitleTrack, len(subtitleStreams)-1), http.StatusBadRequest)
			return watchRoomSettings{}, false
		}
	}

	// Direct playback serves the raw container, so every member hears its first
	// audio track whatever the room stores. The rest mirrors the web client's
	// direct-play rules: MP4 only, and 10-bit / 4:2:2 / 4:4:4 H.264 does not decode.
	if req.Mode == watchRoomPlaybackModeDirect {
		if req.AudioTrack != 0 {
			helpers.ErrorJSON(w, errors.New("direct playback always uses the first audio track; choose another playback mode to pick a different one"), http.StatusBadRequest)
			return watchRoomSettings{}, false
		}

		if !directPlayAudioSelectionUnambiguous(audioStreams) {
			helpers.ErrorJSON(w, errors.New("direct playback cannot guarantee which audio track this movie plays; choose another playback mode"), http.StatusBadRequest)
			return watchRoomSettings{}, false
		}

		// The first stream is what browsers play; an undecodable codec plays
		// silently.
		if len(audioStreams) > 0 && !helpers.IsBrowserDirectPlayAudio(audioStreams[0].Codec) {
			helpers.ErrorJSON(w, errors.New("browsers cannot play this movie's audio directly; choose another playback mode"), http.StatusBadRequest)
			return watchRoomSettings{}, false
		}

		if videoContentType(movie.Container, movie.MimeType) != mp4ContentType {
			helpers.ErrorJSON(w, errors.New("direct playback is only available for MP4 movies; choose another playback mode"), http.StatusBadRequest)
			return watchRoomSettings{}, false
		}

		videoStreams, err := app.Queries.GetVideoStreamsByMovieID(r.Context(), movie.ID)
		if err != nil {
			app.serverError(w, err, "failed to load video streams for watch room", internalServerErrorMessage,
				"movie_id", movie.ID)
			return watchRoomSettings{}, false
		}
		// Zero streams means no playable video, not unknown; the web client
		// refuses too.
		primaryVideo := primaryVideoStream(videoStreams)
		if primaryVideo == nil {
			helpers.ErrorJSON(w, errors.New("this movie has no playable video stream; direct playback is unavailable"), http.StatusBadRequest)
			return watchRoomSettings{}, false
		}

		browserSafe, _ := isBrowserSafeH264RemuxCandidate(primaryVideo)
		if !browserSafe {
			helpers.ErrorJSON(w, errors.New("this movie's video cannot be played directly by browsers; choose another playback mode"), http.StatusBadRequest)
			return watchRoomSettings{}, false
		}
	}

	// Ordinals and stream indices start at 0, so every sql.NullInt64 keeps an
	// explicit Valid: true; helpers.NullInt64 maps 0 to NULL. The tracks' identity
	// (stream index + language) is pinned, so a rescan of a replaced file is
	// detected at playback time.
	settings := watchRoomSettings{
		UpdateWatchRoomSettingsParams: database.UpdateWatchRoomSettingsParams{
			PlaybackMode: req.Mode,
			AudioTrack:   req.AudioTrack,
		},
		audioStreams: audioStreams,
	}
	if movieHasAudio {
		selectedAudio := audioStreams[req.AudioTrack]
		settings.AudioStreamIndex = sql.NullInt64{Int64: selectedAudio.StreamIndex, Valid: true}
		settings.AudioLanguage = selectedAudio.Language
	}
	if req.SubtitleTrack != nil {
		selectedSubtitle := subtitleStreams[*req.SubtitleTrack]
		settings.SubtitleTrack = sql.NullInt64{Int64: *req.SubtitleTrack, Valid: true}
		settings.SubtitleStreamIndex = sql.NullInt64{Int64: selectedSubtitle.StreamIndex, Valid: true}
		settings.SubtitleLanguage = selectedSubtitle.Language
	}
	return settings, true
}

func (app *Application) UpdateWatchRoomSettings(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	roomID, ok := parseIDParam(w, r, "id", "invalid room id")
	if !ok {
		return
	}

	var req watchRoomSettingsRequest
	ok = readRequestJSON(w, r, &req)
	if !ok {
		return
	}
	validationErr := req.validate()
	if validationErr != nil {
		helpers.ErrorJSON(w, validationErr, http.StatusBadRequest)
		return
	}

	ownerUserID, err := app.Queries.GetWatchRoomByID(r.Context(), roomID)
	if err != nil {
		app.lookupFailed(w, err, "room not found", "failed to fetch watch room for settings update", internalServerErrorMessage, "room_id", roomID)
		return
	}
	if ownerUserID != userID {
		helpers.ErrorJSON(w, errors.New("only the room owner can change its playback settings"), http.StatusForbidden)
		return
	}

	owner := database.GetWatchRoomForMemberParams{ID: roomID, UserID: userID}
	room, err := app.Queries.GetWatchRoomForMember(r.Context(), owner)
	if err != nil {
		app.lookupFailed(w, err, "room not found", "failed to fetch watch room for settings update", internalServerErrorMessage, "room_id", roomID)
		return
	}
	// The room goes with its movie.
	movie, err := app.Queries.GetMovieByID(r.Context(), room.MovieID)
	if err != nil {
		app.lookupFailed(w, err, "room not found", "failed to fetch movie for watch room settings", internalServerErrorMessage, "room_id", roomID)
		return
	}

	settings, ok := app.resolveWatchRoomSettings(w, r, movie, req)
	if !ok {
		return
	}

	err = app.changeWatchRoomSettings(r.Context(), owner, settings)
	if err != nil {
		app.lookupFailed(w, err, "room not found", "failed to update watch room settings", internalServerErrorMessage, "room_id", roomID)
		return
	}

	app.writeUpdatedWatchRoom(w, r, roomID, userID)
}

func watchRoomSettingsOf(room database.WatchRoom) database.UpdateWatchRoomSettingsParams {
	return database.UpdateWatchRoomSettingsParams{
		PlaybackMode:        room.PlaybackMode,
		AudioTrack:          room.AudioTrack,
		SubtitleTrack:       room.SubtitleTrack,
		AudioStreamIndex:    room.AudioStreamIndex,
		AudioLanguage:       room.AudioLanguage,
		SubtitleStreamIndex: room.SubtitleStreamIndex,
		SubtitleLanguage:    room.SubtitleLanguage,
		ID:                  room.ID,
	}
}

// The subtitles are a file of their own, so another subtitle track alone keeps the
// stream. An audio pin that moved under the same track is a replaced file.
func watchRoomStreamOutdated(before, after database.UpdateWatchRoomSettingsParams) bool {
	return before.PlaybackMode != after.PlaybackMode ||
		before.AudioTrack != after.AudioTrack ||
		before.AudioStreamIndex != after.AudioStreamIndex ||
		before.AudioLanguage != after.AudioLanguage
}

// sql.ErrNoRows when the room was deleted meanwhile. One change at a time, so the
// members hear them in the order the database took them.
func (app *Application) changeWatchRoomSettings(ctx context.Context, owner database.GetWatchRoomForMemberParams, settings watchRoomSettings) error {
	app.watchRoomSettingsMu.Lock()
	defer app.watchRoomSettingsMu.Unlock()

	room, err := app.Queries.GetWatchRoomForMember(ctx, owner)
	if err != nil {
		return err
	}
	before := watchRoomSettingsOf(room)
	after := settings.UpdateWatchRoomSettingsParams
	after.ID = room.ID
	if before == after {
		return nil
	}

	updated, err := app.Queries.UpdateWatchRoomSettings(ctx, after)
	if err != nil {
		return err
	}
	if updated == 0 {
		return sql.ErrNoRows
	}

	app.WatchRoomAuthCache.invalidateRoom(room.ID)
	outdated := watchRoomStreamOutdated(before, after)
	stream, streams := app.WatchRoomHub.settingsChanged(room.ID, watchRoomEventSettings{
		PlaybackMode:  after.PlaybackMode,
		AudioTrack:    after.AudioTrack,
		SubtitleTrack: helpers.Int64PtrFromNull(after.SubtitleTrack),
	}, outdated)
	if outdated {
		// The stream from 0 of clients that know no windows too: they load it again.
		// Not the new one, which a member can have asked for by now.
		app.HLS.retireRoomWindows(room.ID, func(window int64) bool {
			return !streams || window < stream.Window
		})
	}
	return nil
}

// The window of a stream from 0 does not tell one that was still starting when the
// settings changed, and so was not there to be retired: ends it when `room`, which
// it was started for, is no longer what the room plays.
func (app *Application) dropOutdatedWholeFilm(ctx context.Context, room database.WatchRoom) error {
	now, err := app.loadAuthorizedWatchRoom(ctx, room.ID, room.OwnerUserID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && !watchRoomStreamOutdated(watchRoomSettingsOf(room), watchRoomSettingsOf(now)) {
		return nil
	}
	app.HLS.dropRoomWindow(room.ID, watchRoomWholeFilmWindow)
	return errHLSSessionNotFound
}
