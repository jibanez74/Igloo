package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

const watchRoomPlaybackModeDirect = "direct"

type watchRoomListItem struct {
	ID           int64         `json:"id"`
	MovieID      int64         `json:"movie_id"`
	MovieTitle   string        `json:"movie_title"`
	MoviePoster  *string       `json:"movie_poster"`
	Owner        userSummary   `json:"owner"`
	Members      []userSummary `json:"members"`
	PlaybackMode string        `json:"playback_mode"`
	IsOwner      bool          `json:"is_owner"`
	CreatedAt    string        `json:"created_at"`
}

type watchRoomDetail struct {
	ID            int64         `json:"id"`
	MovieID       int64         `json:"movie_id"`
	MovieTitle    string        `json:"movie_title"`
	MoviePoster   *string       `json:"movie_poster"`
	Owner         userSummary   `json:"owner"`
	Members       []userSummary `json:"members"`
	PlaybackMode  string        `json:"playback_mode"`
	AudioTrack    int64         `json:"audio_track"`
	SubtitleTrack *int64        `json:"subtitle_track"`
	IsOwner       bool          `json:"is_owner"`
	CreatedAt     string        `json:"created_at"`
	// Null when the film's length is unknown.
	MovieDurationSec *float64 `json:"movie_duration_sec"`
	// Null in a direct-mode room.
	Stream *watchRoomStream `json:"stream"`
}

type createWatchRoomRequest struct {
	MovieID        int64   `json:"movie_id"`
	Mode           string  `json:"mode"`
	AudioTrack     int64   `json:"audio_track"`
	SubtitleTrack  *int64  `json:"subtitle_track"`
	InvitedUserIDs []int64 `json:"invited_user_ids"`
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

func deduplicateAndFilterUserIDs(ids []int64, ownerID int64) []int64 {
	seen := make(map[int64]bool)
	result := []int64{}
	for _, id := range ids {
		if id == ownerID || seen[id] {
			continue
		}
		seen[id] = true
		result = append(result, id)
	}
	return result
}

func (app *Application) loadRoomMembers(ctx context.Context, roomID int64) ([]userSummary, error) {
	rows, err := app.Queries.GetWatchRoomMembers(ctx, roomID)
	if err != nil {
		return nil, err
	}
	members := make([]userSummary, len(rows))
	for i, row := range rows {
		members[i] = userSummary{ID: row.ID, Name: row.Name, Avatar: helpers.StringPtrFromNull(row.Avatar)}
	}
	return members, nil
}

func findMemberByID(members []userSummary, id int64) (userSummary, bool) {
	for _, m := range members {
		if m.ID == id {
			return m, true
		}
	}
	return userSummary{}, false
}

func (app *Application) GetWatchRooms(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	rooms, err := app.Queries.GetWatchRoomsForUser(r.Context(), userID)
	if err != nil {
		app.serverError(w, err, "failed to fetch watch rooms", internalServerErrorMessage, "user_id", userID)
		return
	}

	roomIDs := make([]int64, 0, len(rooms))
	for _, room := range rooms {
		roomIDs = append(roomIDs, room.ID)
	}

	memberRows, err := app.Queries.GetWatchRoomMembersByRoomIDs(r.Context(), roomIDs)
	if err != nil {
		app.serverError(w, err, "failed to fetch members for watch rooms", internalServerErrorMessage, "user_id", userID)
		return
	}

	membersByRoomID := make(map[int64][]userSummary, len(roomIDs))
	for _, row := range memberRows {
		membersByRoomID[row.RoomID] = append(membersByRoomID[row.RoomID], userSummary{
			ID:     row.ID,
			Name:   row.Name,
			Avatar: helpers.StringPtrFromNull(row.Avatar),
		})
	}

	items := make([]watchRoomListItem, 0, len(rooms))
	for _, room := range rooms {
		members := membersByRoomID[room.ID]
		owner, _ := findMemberByID(members, room.OwnerUserID)

		items = append(items, watchRoomListItem{
			ID:           room.ID,
			MovieID:      room.MovieID,
			MovieTitle:   room.MovieTitle,
			MoviePoster:  helpers.StringPtrFromNull(room.MoviePosterPath),
			Owner:        owner,
			Members:      members,
			PlaybackMode: room.PlaybackMode,
			IsOwner:      room.OwnerUserID == userID,
			CreatedAt:    room.CreatedAt,
		})
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"rooms": items}})
}

// One joined query authorizes and returns the room, as the media handlers and
// WebSocket upgrade do. Unknown room and non-member both give 403 (ids are
// guessable); join and delete give 404 for an unknown room per their contract.
func (app *Application) GetWatchRoom(w http.ResponseWriter, r *http.Request) {
	room, userID, ok := app.loadAuthorizedWatchRoomForRequest(w, r)
	if !ok {
		return
	}

	app.writeWatchRoomDetail(w, r, room, userID)
}

func (app *Application) writeWatchRoomDetail(w http.ResponseWriter, r *http.Request, room database.WatchRoom, userID int64) {
	roomID := room.ID

	movie, err := app.Queries.GetMovieByID(r.Context(), room.MovieID)
	if err != nil {
		app.serverError(w, err, "failed to fetch movie for watch room", internalServerErrorMessage,
			"room_id", roomID, "movie_id", room.MovieID)
		return
	}

	members, err := app.loadRoomMembers(r.Context(), roomID)
	if err != nil {
		app.serverError(w, err, "failed to fetch members for watch room", internalServerErrorMessage, "room_id", roomID)
		return
	}

	owner, _ := findMemberByID(members, room.OwnerUserID)

	var subtitleTrack *int64
	if room.SubtitleTrack.Valid {
		subtitleTrack = &room.SubtitleTrack.Int64
	}

	var stream *watchRoomStream
	if room.PlaybackMode != watchRoomPlaybackModeDirect {
		current := app.currentWatchRoomStream(roomID)
		stream = &current
	}

	detail := watchRoomDetail{
		ID:            room.ID,
		MovieID:       room.MovieID,
		MovieTitle:    movie.Title,
		MoviePoster:   helpers.StringPtrFromNull(movie.PosterPath),
		Owner:         owner,
		Members:       members,
		PlaybackMode:  room.PlaybackMode,
		AudioTrack:    room.AudioTrack,
		SubtitleTrack: subtitleTrack,
		IsOwner:       room.OwnerUserID == userID,
		CreatedAt:     room.CreatedAt,

		MovieDurationSec: helpers.Float64PtrFromNull(movie.Duration),
		Stream:           stream,
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"room": detail}})
}

func (app *Application) CreateWatchRoom(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	var req createWatchRoomRequest
	ok := readRequestJSON(w, r, &req)
	if !ok {
		return
	}

	if req.MovieID <= 0 {
		helpers.ErrorJSON(w, errors.New("movie_id is required"), http.StatusBadRequest)
		return
	}

	if req.Mode == "" {
		helpers.ErrorJSON(w, errors.New("mode is required"), http.StatusBadRequest)
		return
	}

	if !isValidPlaybackMode(req.Mode) {
		helpers.ErrorJSON(w, errors.New("invalid playback mode"), http.StatusBadRequest)
		return
	}

	if req.AudioTrack < 0 {
		helpers.ErrorJSON(w, errors.New("audio_track must be non-negative"), http.StatusBadRequest)
		return
	}

	if req.SubtitleTrack != nil && *req.SubtitleTrack < 0 {
		helpers.ErrorJSON(w, errors.New("subtitle_track must be non-negative"), http.StatusBadRequest)
		return
	}

	movie, err := app.Queries.GetMovieByID(r.Context(), req.MovieID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			helpers.ErrorJSON(w, errors.New(movieNotFoundMessage), http.StatusBadRequest)
			return
		}
		app.serverError(w, err, "failed to verify movie for watch room", internalServerErrorMessage, "movie_id", req.MovieID)
		return
	}

	// audio_track is an ordinal into the movie's audio streams: validate it, or
	// playback fails on the first manifest after members were invited.
	audioStreams, err := app.Queries.GetAudioStreamsByMovieID(r.Context(), req.MovieID)
	if err != nil {
		app.serverError(w, err, "failed to load audio streams for watch room", internalServerErrorMessage,
			"movie_id", req.MovieID)
		return
	}

	movieHasAudio := len(audioStreams) > 0
	if !movieHasAudio && req.AudioTrack != 0 {
		helpers.ErrorJSON(w, errors.New("audio_track is not valid for a movie without audio"), http.StatusBadRequest)
		return
	}

	audioTrackOutOfRange := movieHasAudio && req.AudioTrack >= int64(len(audioStreams))
	if audioTrackOutOfRange {
		helpers.ErrorJSON(w, fmt.Errorf("audio track %d out of range (0-%d)", req.AudioTrack, len(audioStreams)-1), http.StatusBadRequest)
		return
	}

	var subtitleStreams []database.Subtitle
	if req.SubtitleTrack != nil {
		subtitleStreams, err = app.Queries.GetSubtitlesByMovieID(r.Context(), req.MovieID)
		if err != nil {
			app.serverError(w, err, "failed to load subtitles for watch room", internalServerErrorMessage,
				"movie_id", req.MovieID)
			return
		}
		if len(subtitleStreams) == 0 {
			helpers.ErrorJSON(w, errors.New("subtitle_track is not valid for a movie without subtitles"), http.StatusBadRequest)
			return
		}
		if *req.SubtitleTrack >= int64(len(subtitleStreams)) {
			helpers.ErrorJSON(w, fmt.Errorf("subtitle track %d out of range (0-%d)", *req.SubtitleTrack, len(subtitleStreams)-1), http.StatusBadRequest)
			return
		}
	}

	// Direct playback serves the raw container, so every member hears its first
	// audio track whatever the room stores. The rest mirrors the web client's
	// direct-play rules: MP4 only, and 10-bit / 4:2:2 / 4:4:4 H.264 does not decode.
	if req.Mode == watchRoomPlaybackModeDirect {
		if req.AudioTrack != 0 {
			helpers.ErrorJSON(w, errors.New("direct playback always uses the first audio track; choose another playback mode to pick a different one"), http.StatusBadRequest)
			return
		}

		if !directPlayAudioSelectionUnambiguous(audioStreams) {
			helpers.ErrorJSON(w, errors.New("direct playback cannot guarantee which audio track this movie plays; choose another playback mode"), http.StatusBadRequest)
			return
		}

		// The first stream is what browsers play; an undecodable codec plays
		// silently.
		if len(audioStreams) > 0 && !helpers.IsBrowserDirectPlayAudio(audioStreams[0].Codec) {
			helpers.ErrorJSON(w, errors.New("browsers cannot play this movie's audio directly; choose another playback mode"), http.StatusBadRequest)
			return
		}

		if videoContentType(movie.Container, movie.MimeType) != mp4ContentType {
			helpers.ErrorJSON(w, errors.New("direct playback is only available for MP4 movies; choose another playback mode"), http.StatusBadRequest)
			return
		}

		videoStreams, err := app.Queries.GetVideoStreamsByMovieID(r.Context(), req.MovieID)
		if err != nil {
			app.serverError(w, err, "failed to load video streams for watch room", internalServerErrorMessage,
				"movie_id", req.MovieID)
			return
		}
		// Zero streams means no playable video, not unknown; the web client
		// refuses too.
		primaryVideo := primaryVideoStream(videoStreams)
		if primaryVideo == nil {
			helpers.ErrorJSON(w, errors.New("this movie has no playable video stream; direct playback is unavailable"), http.StatusBadRequest)
			return
		}

		browserSafe, _ := isBrowserSafeH264RemuxCandidate(primaryVideo)
		if !browserSafe {
			helpers.ErrorJSON(w, errors.New("this movie's video cannot be played directly by browsers; choose another playback mode"), http.StatusBadRequest)
			return
		}
	}

	invitedIDs := deduplicateAndFilterUserIDs(req.InvitedUserIDs, userID)

	if len(invitedIDs) > 0 {
		count, err := app.Queries.CountUsersByIDs(r.Context(), invitedIDs)
		if err != nil {
			app.serverError(w, err, "failed to validate invited user IDs", internalServerErrorMessage)
			return
		}
		if count != int64(len(invitedIDs)) {
			helpers.ErrorJSON(w, errors.New("one or more invited users do not exist"), http.StatusBadRequest)
			return
		}
	}

	// Ordinals and stream indices start at 0, so every sql.NullInt64 keeps an
	// explicit Valid: true; helpers.NullInt64 maps 0 to NULL.
	var subtitleTrack sql.NullInt64
	if req.SubtitleTrack != nil {
		subtitleTrack = sql.NullInt64{Int64: *req.SubtitleTrack, Valid: true}
	}

	// Pin the tracks' identity (stream index + language) so a rescan of a replaced
	// file is detected at playback time.
	var audioStreamIndex sql.NullInt64
	var audioLanguage sql.NullString
	if movieHasAudio {
		selectedAudio := audioStreams[req.AudioTrack]
		audioStreamIndex = sql.NullInt64{Int64: selectedAudio.StreamIndex, Valid: true}
		audioLanguage = selectedAudio.Language
	}

	var subtitleStreamIndex sql.NullInt64
	var subtitleLanguage sql.NullString
	if req.SubtitleTrack != nil {
		selectedSubtitle := subtitleStreams[*req.SubtitleTrack]
		subtitleStreamIndex = sql.NullInt64{Int64: selectedSubtitle.StreamIndex, Valid: true}
		subtitleLanguage = selectedSubtitle.Language
	}

	tx, err := app.DB.BeginTx(r.Context(), nil)
	if err != nil {
		app.serverError(w, err, "failed to begin transaction for watch room creation", internalServerErrorMessage)
		return
	}

	defer func() { _ = tx.Rollback() }()

	qtx := app.Queries.WithTx(tx)

	room, err := qtx.CreateWatchRoom(r.Context(), database.CreateWatchRoomParams{
		OwnerUserID:         userID,
		MovieID:             req.MovieID,
		PlaybackMode:        req.Mode,
		AudioTrack:          req.AudioTrack,
		SubtitleTrack:       subtitleTrack,
		AudioStreamIndex:    audioStreamIndex,
		AudioLanguage:       audioLanguage,
		SubtitleStreamIndex: subtitleStreamIndex,
		SubtitleLanguage:    subtitleLanguage,
	})
	if err != nil {
		app.serverError(w, err, "failed to create watch room", internalServerErrorMessage)
		return
	}

	for _, memberID := range append([]int64{userID}, invitedIDs...) {
		err = qtx.AddWatchRoomMember(r.Context(), database.AddWatchRoomMemberParams{
			RoomID: room.ID,
			UserID: memberID,
		})
		if err != nil {
			app.serverError(w, err, "failed to add watch room member", internalServerErrorMessage,
				"room_id", room.ID, "user_id", memberID)
			return
		}
	}

	// Before anybody can find the room and move it: a failed start of this window
	// ends the room only while it is still the room's.
	var first watchRoomStream
	if req.Mode != watchRoomPlaybackModeDirect {
		first = app.currentWatchRoomStream(room.ID)
	}

	if err = tx.Commit(); err != nil {
		app.WatchRoomHub.deleteRoom(room.ID)
		app.serverError(w, err, "failed to commit watch room transaction", internalServerErrorMessage)
		return
	}

	if req.Mode != watchRoomPlaybackModeDirect {
		_, warmErr := app.GetOrCreateRoomHLSSession(context.Background(), room, first, &movie, audioStreams)
		rolledBack := false
		if warmErr != nil {
			var deleteErr error
			rolledBack, deleteErr = app.rollBackWatchRoom(room.ID, first.Window)
			if deleteErr != nil {
				app.Logger.Error(
					"hls warm-up failed and watch room rollback delete failed",
					"warm_up_error", warmErr,
					"delete_error", deleteErr,
					"room_id", room.ID,
				)
				helpers.ErrorJSON(w, errors.New("failed to start playback session for this room and failed to roll back the room"), http.StatusInternalServerError)
				return
			}
		}
		if rolledBack {
			// Another request can have started the stream after all.
			app.HLS.stopRoom(room.ID)
			app.WatchRoomHub.deleteRoom(room.ID)
			// A room start never parks for a permit: a full pool means try again
			// shortly.
			atCapacity := isHLSCapacityError(warmErr)
			if atCapacity {
				app.Logger.Warn("hls warm-up refused for capacity; rolled back watch room", "warm_up_error", warmErr, "room_id", room.ID)
				w.Header().Set("Retry-After", strconv.Itoa(hlsTranscodeBusyRetryAfterSec))
				helpers.ErrorJSON(w, errors.New("the server has no room to start this stream right now; try again in a moment"), http.StatusServiceUnavailable)
				return
			}
			app.Logger.Error("hls warm-up failed; rolled back watch room", "warm_up_error", warmErr, "room_id", room.ID)
			helpers.ErrorJSON(w, errors.New("failed to start playback session for this room"), http.StatusInternalServerError)
			return
		}
		if warmErr != nil {
			app.Logger.Warn("hls warm-up failed; kept the watch room, which has moved to another stream", "warm_up_error", warmErr, "room_id", room.ID)
		}
	}

	helpers.WriteJSON(w, http.StatusCreated, helpers.JSONResponse{Data: map[string]any{"room_id": room.ID}})
}

// Deletes a room whose first stream failed, unless it has moved on from that window:
// an invited member can be there already and take the room elsewhere, also while a
// client that knows no windows still waits for the stream. Its sessions and its
// place in the hub are left to the caller.
func (app *Application) rollBackWatchRoom(roomID, firstWindow int64) (bool, error) {
	over := app.WatchRoomHub.endInWindow(roomID, firstWindow)
	if !over {
		return false, nil
	}
	err := app.deleteWatchRoom(context.Background(), roomID)
	if err != nil {
		app.WatchRoomHub.keepRoom(roomID)
		return false, err
	}
	return true, nil
}

func (app *Application) JoinWatchRoom(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	roomID, ok := parseIDParam(w, r, "id", "invalid room id")
	if !ok {
		return
	}

	isMember, err := app.Queries.IsWatchRoomMember(r.Context(), database.IsWatchRoomMemberParams{
		RoomID: roomID,
		UserID: userID,
	})
	if err != nil {
		app.lookupFailed(w, err, "room not found", "failed to check room membership for join", internalServerErrorMessage,
			"room_id", roomID, "user_id", userID)
		return
	}
	if !isMember {
		helpers.ErrorJSON(w, errors.New(accessDeniedMessage), http.StatusForbidden)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"room_id": roomID, "joined": true}})
}

func (app *Application) DeleteWatchRoom(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	roomID, ok := parseIDParam(w, r, "id", "invalid room id")
	if !ok {
		return
	}

	ownerUserID, err := app.Queries.GetWatchRoomByID(r.Context(), roomID)
	if err != nil {
		app.lookupFailed(w, err, "room not found", "failed to fetch watch room for delete", internalServerErrorMessage, "room_id", roomID)
		return
	}

	if ownerUserID != userID {
		helpers.ErrorJSON(w, errors.New("only the room owner can delete this room"), http.StatusForbidden)
		return
	}

	err = app.deleteWatchRoom(r.Context(), roomID)
	if err != nil {
		app.serverError(w, err, "failed to delete watch room", internalServerErrorMessage, "room_id", roomID)
		return
	}

	app.HLS.stopRoom(roomID)
	app.WatchRoomHub.deleteRoom(roomID)

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"deleted": true}})
}

type updateWatchRoomMembersRequest struct {
	InvitedUserIDs []int64 `json:"invited_user_ids"`
}

// Removed members lose access at once: cached authorization dropped, open sockets
// get room_access_revoked; everyone else gets members_changed.
func (app *Application) UpdateWatchRoomMembers(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	roomID, ok := parseIDParam(w, r, "id", "invalid room id")
	if !ok {
		return
	}

	var req updateWatchRoomMembersRequest
	ok = readRequestJSON(w, r, &req)
	if !ok {
		return
	}
	if req.InvitedUserIDs == nil {
		helpers.ErrorJSON(w, errors.New("invited_user_ids is required"), http.StatusBadRequest)
		return
	}

	ownerUserID, err := app.Queries.GetWatchRoomByID(r.Context(), roomID)
	if err != nil {
		app.lookupFailed(w, err, "room not found", "failed to fetch watch room for member update", internalServerErrorMessage, "room_id", roomID)
		return
	}
	if ownerUserID != userID {
		helpers.ErrorJSON(w, errors.New("only the room owner can change who is invited"), http.StatusForbidden)
		return
	}

	invitedIDs := deduplicateAndFilterUserIDs(req.InvitedUserIDs, userID)
	if len(invitedIDs) > 0 {
		count, err := app.Queries.CountUsersByIDs(r.Context(), invitedIDs)
		if err != nil {
			app.serverError(w, err, "failed to validate invited user IDs", internalServerErrorMessage)
			return
		}
		if count != int64(len(invitedIDs)) {
			helpers.ErrorJSON(w, errors.New("one or more invited users do not exist"), http.StatusBadRequest)
			return
		}
	}

	removedIDs, changed, err := app.replaceWatchRoomInvitees(r.Context(), roomID, userID, invitedIDs)
	if errors.Is(err, errWatchRoomDeleted) {
		helpers.ErrorJSON(w, errors.New("room not found"), http.StatusNotFound)
		return
	}
	if err != nil {
		app.serverError(w, err, "failed to update watch room members", internalServerErrorMessage, "room_id", roomID)
		return
	}

	if changed {
		app.WatchRoomAuthCache.invalidateRoom(roomID)
		app.WatchRoomHub.revokeMembers(roomID, removedIDs)
		app.announceWatchRoomMembers(r.Context(), roomID)
	}

	app.writeUpdatedWatchRoom(w, r, roomID, userID)
}

// The room can be deleted between commit and this read: that is the documented
// 404, not GetWatchRoom's 403. Skips the membership cache, which could outlive a
// deletion.
func (app *Application) writeUpdatedWatchRoom(w http.ResponseWriter, r *http.Request, roomID, userID int64) {
	room, err := app.Queries.GetWatchRoomForMember(r.Context(), database.GetWatchRoomForMemberParams{
		ID:     roomID,
		UserID: userID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		helpers.ErrorJSON(w, errors.New("room not found"), http.StatusNotFound)
		return
	}
	if err != nil {
		app.serverError(w, err, "failed to reload watch room after member update", internalServerErrorMessage,
			"room_id", roomID)
		return
	}

	app.writeWatchRoomDetail(w, r, room, userID)
}

// Returns the users removed and whether anything changed, or
// errWatchRoomDeleted when the room went since the owner check.
func (app *Application) replaceWatchRoomInvitees(ctx context.Context, roomID, ownerID int64, invitedIDs []int64) ([]int64, bool, error) {
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	qtx := app.Queries.WithTx(tx)
	_, err = qtx.GetWatchRoomByID(ctx, roomID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, errWatchRoomDeleted
	}
	if err != nil {
		return nil, false, err
	}
	currentIDs, err := qtx.ListWatchRoomMemberIDs(ctx, roomID)
	if err != nil {
		return nil, false, err
	}

	wanted := make(map[int64]bool, len(invitedIDs)+1)
	wanted[ownerID] = true
	for _, id := range invitedIDs {
		wanted[id] = true
	}
	current := make(map[int64]bool, len(currentIDs))
	for _, id := range currentIDs {
		current[id] = true
	}

	removedIDs := []int64{}
	for _, id := range currentIDs {
		if wanted[id] {
			continue
		}
		_, err = qtx.RemoveWatchRoomMember(ctx, database.RemoveWatchRoomMemberParams{RoomID: roomID, UserID: id})
		if err != nil {
			return nil, false, err
		}
		removedIDs = append(removedIDs, id)
	}

	added := 0
	for _, id := range invitedIDs {
		if current[id] {
			continue
		}
		err = qtx.AddWatchRoomMember(ctx, database.AddWatchRoomMemberParams{RoomID: roomID, UserID: id})
		if err != nil {
			return nil, false, err
		}
		added++
	}

	if len(removedIDs) == 0 && added == 0 {
		return removedIDs, false, nil
	}
	return removedIDs, true, tx.Commit()
}

// The owner cannot leave; they close the room. The caller's other sockets get
// room_access_revoked, the rest members_changed.
func (app *Application) LeaveWatchRoom(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	roomID, ok := parseIDParam(w, r, "id", "invalid room id")
	if !ok {
		return
	}

	ownerUserID, err := app.Queries.GetWatchRoomByID(r.Context(), roomID)
	if err != nil {
		app.lookupFailed(w, err, "room not found", "failed to fetch watch room for leave", internalServerErrorMessage, "room_id", roomID)
		return
	}
	if ownerUserID == userID {
		helpers.ErrorJSON(w, errors.New("the room owner cannot leave; close the room instead"), http.StatusConflict)
		return
	}

	removed, err := app.Queries.RemoveWatchRoomMember(r.Context(), database.RemoveWatchRoomMemberParams{
		RoomID: roomID,
		UserID: userID,
	})
	if err != nil {
		app.serverError(w, err, "failed to leave watch room", internalServerErrorMessage, "room_id", roomID, "user_id", userID)
		return
	}
	if removed == 0 {
		helpers.ErrorJSON(w, errors.New(accessDeniedMessage), http.StatusForbidden)
		return
	}

	app.WatchRoomAuthCache.invalidateRoom(roomID)
	app.WatchRoomHub.revokeMembers(roomID, []int64{userID})
	app.announceWatchRoomMembers(r.Context(), roomID)

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"left": true}})
}

// A failed read is skipped: the change is committed and clients re-read the room.
func (app *Application) announceWatchRoomMembers(ctx context.Context, roomID int64) {
	members, err := app.loadRoomMembers(ctx, roomID)
	if err != nil {
		app.Logger.Error("failed to load watch room members to announce", "error", err, "room_id", roomID)
		return
	}
	app.WatchRoomHub.membersChanged(roomID, members)
}
