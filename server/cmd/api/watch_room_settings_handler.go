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

// The ids say which tracks the owner saw at those places. A scan of another file
// never uses them again.
type updateWatchRoomSettingsRequest struct {
	watchRoomSettingsRequest
	AudioStreamID *int64 `json:"audio_stream_id"`
	SubtitleID    *int64 `json:"subtitle_id"`
}

var errWatchRoomTracksReplaced = errors.New("this movie's file has changed; choose its tracks again")

// errWatchRoomTracksReplaced when the movie has other tracks than the owner chose.
func (req updateWatchRoomSettingsRequest) checkTracks(ctx context.Context, queries *database.Queries, movieID int64) error {
	if req.AudioStreamID != nil {
		streams, err := queries.GetAudioStreamsByMovieID(ctx, movieID)
		if err != nil {
			return fmt.Errorf("load audio streams of movie %d: %w", movieID, err)
		}
		if req.AudioTrack >= int64(len(streams)) || streams[req.AudioTrack].ID != *req.AudioStreamID {
			return errWatchRoomTracksReplaced
		}
	}
	if req.SubtitleID != nil && req.SubtitleTrack != nil {
		subtitles, err := queries.GetSubtitlesByMovieID(ctx, movieID)
		if err != nil {
			return fmt.Errorf("load subtitles of movie %d: %w", movieID, err)
		}
		if *req.SubtitleTrack >= int64(len(subtitles)) || subtitles[*req.SubtitleTrack].ID != *req.SubtitleID {
			return errWatchRoomTracksReplaced
		}
	}
	return nil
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

// A choice that the movie cannot play; the text is for the client.
type watchRoomSettingsRefusedError struct {
	message string
}

func (err *watchRoomSettingsRefusedError) Error() string {
	return err.message
}

func refuseWatchRoomSettings(format string, args ...any) (watchRoomSettings, error) {
	return watchRoomSettings{}, &watchRoomSettingsRefusedError{message: fmt.Sprintf(format, args...)}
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

// A *watchRoomSettingsRefusedError when the movie cannot play that way.
func resolveWatchRoomSettings(ctx context.Context, queries *database.Queries, movie database.Movie, req watchRoomSettingsRequest) (watchRoomSettings, error) {
	// audio_track is an ordinal into the movie's audio streams: validate it, or
	// playback fails on the first manifest after members were invited.
	audioStreams, err := queries.GetAudioStreamsByMovieID(ctx, movie.ID)
	if err != nil {
		return watchRoomSettings{}, fmt.Errorf("load audio streams of movie %d: %w", movie.ID, err)
	}

	movieHasAudio := len(audioStreams) > 0
	if !movieHasAudio && req.AudioTrack != 0 {
		return refuseWatchRoomSettings("audio_track is not valid for a movie without audio")
	}

	audioTrackOutOfRange := movieHasAudio && req.AudioTrack >= int64(len(audioStreams))
	if audioTrackOutOfRange {
		return refuseWatchRoomSettings("audio track %d out of range (0-%d)", req.AudioTrack, len(audioStreams)-1)
	}

	var subtitleStreams []database.Subtitle
	if req.SubtitleTrack != nil {
		subtitleStreams, err = queries.GetSubtitlesByMovieID(ctx, movie.ID)
		if err != nil {
			return watchRoomSettings{}, fmt.Errorf("load subtitles of movie %d: %w", movie.ID, err)
		}
		if len(subtitleStreams) == 0 {
			return refuseWatchRoomSettings("subtitle_track is not valid for a movie without subtitles")
		}
		if *req.SubtitleTrack >= int64(len(subtitleStreams)) {
			return refuseWatchRoomSettings("subtitle track %d out of range (0-%d)", *req.SubtitleTrack, len(subtitleStreams)-1)
		}
	}

	// Direct playback serves the raw container, so every member hears its first
	// audio track whatever the room stores. The rest mirrors the web client's
	// direct-play rules: MP4 only, and 10-bit / 4:2:2 / 4:4:4 H.264 does not decode.
	if req.Mode == watchRoomPlaybackModeDirect {
		if req.AudioTrack != 0 {
			return refuseWatchRoomSettings("direct playback always uses the first audio track; choose another playback mode to pick a different one")
		}

		if !directPlayAudioSelectionUnambiguous(audioStreams) {
			return refuseWatchRoomSettings("direct playback cannot guarantee which audio track this movie plays; choose another playback mode")
		}

		// The first stream is what browsers play; an undecodable codec plays
		// silently.
		if len(audioStreams) > 0 && !helpers.IsBrowserDirectPlayAudio(audioStreams[0].Codec) {
			return refuseWatchRoomSettings("browsers cannot play this movie's audio directly; choose another playback mode")
		}

		if videoContentType(movie.Container, movie.MimeType) != mp4ContentType {
			return refuseWatchRoomSettings("direct playback is only available for MP4 movies; choose another playback mode")
		}

		videoStreams, err := queries.GetVideoStreamsByMovieID(ctx, movie.ID)
		if err != nil {
			return watchRoomSettings{}, fmt.Errorf("load video streams of movie %d: %w", movie.ID, err)
		}
		// Zero streams means no playable video, not unknown; the web client
		// refuses too.
		primaryVideo := primaryVideoStream(videoStreams)
		if primaryVideo == nil {
			return refuseWatchRoomSettings("this movie has no playable video stream; direct playback is unavailable")
		}

		browserSafe, _ := isBrowserSafeH264RemuxCandidate(primaryVideo)
		if !browserSafe {
			return refuseWatchRoomSettings("this movie's video cannot be played directly by browsers; choose another playback mode")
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
	return settings, nil
}

// Creating a room starts its stream before the answer; a save only names the next
// one, which would leave every member without a picture. Refuses what the first
// manifest of any profile would: see validateHLSSourceDuration and planHLSSession.
func checkWatchRoomStreamable(ctx context.Context, queries *database.Queries, movie database.Movie) error {
	if !movie.Duration.Valid || movie.Duration.Float64 <= 0 {
		return &watchRoomSettingsRefusedError{message: "the length of this movie is unknown, so the server cannot stream it in another quality; choose direct playback"}
	}
	videoStreams, err := queries.GetVideoStreamsByMovieID(ctx, movie.ID)
	if err != nil {
		return fmt.Errorf("load video streams of movie %d: %w", movie.ID, err)
	}
	if primaryVideoStream(videoStreams) == nil {
		return &watchRoomSettingsRefusedError{message: "this movie has no playable video stream"}
	}
	return nil
}

func (app *Application) UpdateWatchRoomSettings(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	roomID, ok := parseIDParam(w, r, "id", "invalid room id")
	if !ok {
		return
	}

	var req updateWatchRoomSettingsRequest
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
	err = app.changeWatchRoomSettings(r.Context(), owner, req)
	var refused *watchRoomSettingsRefusedError
	isRefused := errors.As(err, &refused)
	if isRefused {
		helpers.ErrorJSON(w, refused, http.StatusBadRequest)
		return
	}
	if errors.Is(err, errWatchRoomTracksReplaced) {
		helpers.ErrorJSON(w, err, http.StatusConflict)
		return
	}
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

func (app *Application) changeWatchRoomSettings(ctx context.Context, owner database.GetWatchRoomForMemberParams, req updateWatchRoomSettingsRequest) error {
	firstWindow, err := app.storeWatchRoomSettings(ctx, owner, req)
	if err != nil {
		return err
	}
	// Without the lock: every room would wait for this FFmpeg to end.
	app.HLS.stopRoomWindows(owner.ID, func(window int64) bool { return window < firstWindow })
	return nil
}

// Returns a number below which the room's windows are over, 0 when it keeps its
// stream; sql.ErrNoRows when it was deleted meanwhile.
// One change at a time, so the members hear them in the order the database took them.
func (app *Application) storeWatchRoomSettings(ctx context.Context, owner database.GetWatchRoomForMemberParams, req updateWatchRoomSettingsRequest) (int64, error) {
	// A scan holds it from its write until it has cleared the caches of the old
	// tracks. Taken first, so that no reader of the settings waits for a scan.
	app.ScannerDBMu.Lock()
	defer app.ScannerDBMu.Unlock()
	app.watchRoomSettingsMu.Lock()
	defer app.watchRoomSettingsMu.Unlock()

	var room database.WatchRoom
	var maxPositionSec float64
	var before, after database.UpdateWatchRoomSettingsParams
	err := app.inTx(ctx, func(qtx *database.Queries) error {
		var err error
		room, err = qtx.GetWatchRoomForMember(ctx, owner)
		if err != nil {
			return err
		}
		movie, err := qtx.GetMovieByID(ctx, room.MovieID)
		if err != nil {
			return err
		}
		maxPositionSec = watchRoomMaxPositionSec(movie.Duration)
		err = req.checkTracks(ctx, qtx, movie.ID)
		if err != nil {
			return err
		}
		settings, err := resolveWatchRoomSettings(ctx, qtx, movie, req.watchRoomSettingsRequest)
		if err != nil {
			return err
		}
		before, after = watchRoomSettingsOf(room), settings.UpdateWatchRoomSettingsParams
		after.ID = room.ID
		if before == after {
			return nil
		}
		if req.Mode != watchRoomPlaybackModeDirect {
			err = checkWatchRoomStreamable(ctx, qtx, movie)
			if err != nil {
				return err
			}
		}
		return qtx.UpdateWatchRoomSettings(ctx, after)
	})
	if err != nil {
		return 0, err
	}
	if before == after {
		return 0, nil
	}

	app.WatchRoomAuthCache.invalidateRoom(owner.ID)
	// The subtitles are a file of their own, so another subtitle track alone keeps the
	// stream. Not if the room's tracks are no longer the file's: a start that opened
	// the replaced file can still be under way.
	_, pinErr := app.verifyWatchRoomStreamPins(context.WithoutCancel(ctx), room)
	otherSubtitles := before
	otherSubtitles.SubtitleTrack = after.SubtitleTrack
	otherSubtitles.SubtitleStreamIndex = after.SubtitleStreamIndex
	otherSubtitles.SubtitleLanguage = after.SubtitleLanguage
	keepsStream := before.SubtitleTrack != after.SubtitleTrack && otherSubtitles == after && pinErr == nil
	streamOutdated := !keepsStream
	version := app.WatchRoomHub.settingsChanged(after, maxPositionSec, streamOutdated)
	if !streamOutdated {
		return 0, nil
	}
	return version, nil
}
