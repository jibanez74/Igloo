package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"

	"github.com/gorilla/websocket"
)

const (
	watchRoomWriteTimeout = 5 * time.Second
	// Deep enough for broadcast bursts without evicting a healthy but momentarily
	// slow writer; a stalled consumer still overflows it.
	watchRoomSendBufferSize = 256
)

var (
	watchRoomReadTimeout = 60 * time.Second
	// Must be shorter than watchRoomReadTimeout so pongs survive throttled
	// client timers.
	watchRoomPingInterval = 40 * time.Second
)

type watchRoomClientEvent struct {
	Type        string   `json:"type"`
	PositionSec *float64 `json:"position_sec,omitempty"`
	CommandID   *int64   `json:"command_id,omitempty"`
}

type watchRoomEventSettings struct {
	PlaybackMode  string `json:"playback_mode"`
	AudioTrack    int64  `json:"audio_track"`
	SubtitleTrack *int64 `json:"subtitle_track"`
	// Grows with every change, as windows do: the larger one is the newer.
	Version int64 `json:"version"`
	// The last version that gave the room another source, a file of its own or a
	// stream; other subtitles alone leave it. 0 until there is one: a member whose
	// player goes on through a restart of the server need not open anything again.
	SourceVersion int64 `json:"source_version,omitempty"`
}

type watchRoomServerEvent struct {
	Type             string                  `json:"type"`
	RoomID           int64                   `json:"room_id"`
	Playback         *watchRoomPlaybackState `json:"playback,omitempty"`
	Stream           *watchRoomStream        `json:"stream,omitempty"`
	Member           *userSummary            `json:"member,omitempty"`
	Members          []userSummary           `json:"members,omitempty"`
	Settings         *watchRoomEventSettings `json:"settings,omitempty"`
	ConnectedUserIDs []int64                 `json:"connected_user_ids,omitempty"`
	Command          string                  `json:"command,omitempty"`
	CommandID        *int64                  `json:"command_id,omitempty"`
}

// Lets revoking the credential (logout, device revocation, password change) close
// the socket, which outlives its request and is never re-checked otherwise.
type watchRoomClientAuth struct {
	deviceID       int64
	sessionToken   string
	sessionVersion int64
}

type watchRoomClient struct {
	conn   *websocket.Conn
	roomID int64
	user   userSummary
	auth   watchRoomClientAuth
	// As read for the connection; nil when that failed.
	movieDurationSec *float64
	send             chan []byte
	done             chan struct{}
	closeOnce        sync.Once
}

func newWatchRoomClient(conn *websocket.Conn, roomID int64, user userSummary) *watchRoomClient {
	return &watchRoomClient{
		conn:   conn,
		roomID: roomID,
		user:   user,
		send:   make(chan []byte, watchRoomSendBufferSize),
		done:   make(chan struct{}),
	}
}

func (client *watchRoomClient) close() {
	client.closeOnce.Do(func() {
		close(client.done)
	})
}

func (client *watchRoomClient) closed() bool {
	select {
	case <-client.done:
		return true
	default:
		return false
	}
}

// A full outbox means a stalled peer: evict it rather than delay the room.
func (client *watchRoomClient) enqueue(payload []byte) {
	select {
	case client.send <- payload:
	default:
		client.close()
	}
}

func (client *watchRoomClient) enqueueEvent(payload watchRoomServerEvent) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	client.enqueue(data)
}

func (client *watchRoomClient) write(messageType int, payload []byte) bool {
	_ = client.conn.SetWriteDeadline(time.Now().Add(watchRoomWriteTimeout))
	return client.conn.WriteMessage(messageType, payload) == nil
}

// Sole writer. On shutdown flushes queued payloads (e.g. room_deleted) before
// closing, which unblocks the read loop.
func (client *watchRoomClient) writePump() {
	ticker := time.NewTicker(watchRoomPingInterval)
	defer func() {
		ticker.Stop()
		client.close()
		_ = client.conn.Close()
	}()

	for {
		select {
		case payload := <-client.send:
			if !client.write(websocket.TextMessage, payload) {
				return
			}
		case <-ticker.C:
			if !client.write(websocket.PingMessage, nil) {
				return
			}
		case <-client.done:
			for {
				select {
				case payload := <-client.send:
					if !client.write(websocket.TextMessage, payload) {
						return
					}
				default:
					return
				}
			}
		}
	}
}

// The largest valid client event is a few dozen bytes.
const watchRoomReadLimit = 4 << 10

// Only room members may upgrade; ErrNoRows means no room or no access, as on the
// HTTP media paths.
func (app *Application) WatchRoomWebSocket(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	roomID, ok := parseIDParam(w, r, "id", "invalid room id")
	if !ok {
		return
	}

	row, err := app.Queries.GetWatchRoomForMemberWithSummary(r.Context(), database.GetWatchRoomForMemberWithSummaryParams{
		ID:     roomID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			helpers.ErrorJSON(w, errors.New(accessDeniedMessage), http.StatusForbidden)
			return
		}
		app.serverError(w, err, "failed to authorize watch room websocket", internalServerErrorMessage,
			"room_id", roomID, "user_id", userID)
		return
	}

	member := userSummary{
		ID:     userID,
		Name:   row.MemberName,
		Avatar: helpers.StringPtrFromNull(row.MemberAvatar),
	}

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool {
		return isAllowedWatchRoomOrigin(r, app.Config.TrustedProxies)
	}}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		app.Logger.Error("failed to upgrade watch room websocket", "error", err, "room_id", row.ID, "user_id", userID)
		return
	}
	conn.SetReadLimit(watchRoomReadLimit)

	// A hijacked connection is not part of the HTTP server's shutdown, which
	// may already be waiting on app.Wait, so the socket is counted only before
	// shutdown begins; after that it closes, as the hub would close it.
	admitted := app.HLS.addWorkUnlessShuttingDown()
	if !admitted {
		_ = conn.Close()
		return
	}
	defer app.Wait.Done()

	client := newWatchRoomClient(conn, row.ID, member)
	client.auth = app.watchRoomClientAuth(r)
	go client.writePump()

	defer func() {
		app.WatchRoomHub.disconnect(client)
		client.close()
	}()

	if !app.connectWatchRoomClient(r.Context(), client) {
		return
	}

	// The room, membership or credential may have gone since the check above; the
	// sweep that ended them ran before this socket was in the hub.
	if !app.watchRoomSocketStillAllowed(r, client) {
		return
	}

	_ = conn.SetReadDeadline(time.Now().Add(watchRoomReadTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(watchRoomReadTimeout))
	})

	for {
		_, rawMessage, err := conn.ReadMessage()
		if err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(watchRoomReadTimeout))

		var event watchRoomClientEvent
		err = json.Unmarshal(rawMessage, &event)
		if err != nil {
			continue
		}

		switch event.Type {
		case "join":
			app.WatchRoomHub.sendSnapshot(client)
		case "ping":
			client.enqueueEvent(watchRoomServerEvent{Type: "pong", RoomID: row.ID})
		case "play", "pause", "seek":
			positionSec := -1.0
			if event.PositionSec != nil {
				positionSec = *event.PositionSec
			}
			app.applyWatchRoomCommand(r.Context(), client, row.MovieID, event.Type, positionSec, event.CommandID)
		}
	}
}

func watchRoomMovieDurationSec(movie database.Movie) float64 {
	return max(movie.Duration.Float64, 0)
}

// A scan can have given the film another file, of another length; nil when the
// read failed. Requires watchRoomSettingsMu and watchRoomDurationMu, so that neither
// a change of the settings nor another read comes between this one and its use.
func (app *Application) readWatchRoomMovieDuration(ctx context.Context, movieID int64) *float64 {
	movie, err := app.Queries.GetMovieByID(ctx, movieID)
	if err != nil {
		return nil
	}
	durationSec := watchRoomMovieDurationSec(movie)
	return &durationSec
}

func (app *Application) applyWatchRoomCommand(ctx context.Context, client *watchRoomClient, movieID int64, eventType string, positionSec float64, commandID *int64) {
	span := app.watchRoomStreamSpan(client.roomID)

	app.watchRoomSettingsMu.RLock()
	defer app.watchRoomSettingsMu.RUnlock()
	app.watchRoomDurationMu.Lock()
	defer app.watchRoomDurationMu.Unlock()
	durationSec := app.readWatchRoomMovieDuration(ctx, movieID)
	if durationSec != nil {
		app.WatchRoomHub.setMovieDuration(client.roomID, *durationSec)
	}
	app.WatchRoomHub.applyPlaybackEvent(client, eventType, positionSec, commandID, span)
}

func (app *Application) watchRoomClientAuth(r *http.Request) watchRoomClientAuth {
	device := deviceAuthFrom(r.Context())
	if device != nil {
		return watchRoomClientAuth{deviceID: device.DeviceID}
	}
	return watchRoomClientAuth{
		sessionToken:   app.SessionManager.Token(r.Context()),
		sessionVersion: app.SessionManager.GetInt64(r.Context(), cookieSessionVersion),
	}
}

// A gone room gets room_deleted, a removed member room_access_revoked, a revoked
// credential nothing; each closes the socket and reports false.
func (app *Application) watchRoomSocketStillAllowed(r *http.Request, client *watchRoomClient) bool {
	ctx := r.Context()

	isMember, err := app.Queries.IsWatchRoomMember(ctx, database.IsWatchRoomMemberParams{
		RoomID: client.roomID,
		UserID: client.user.ID,
	})
	roomGone := errors.Is(err, sql.ErrNoRows)
	if err != nil && !roomGone {
		app.Logger.Error("failed to re-check watch room membership", "error", err,
			"room_id", client.roomID, "user_id", client.user.ID)
		client.close()
		return false
	}
	if !isMember {
		eventType := "room_access_revoked"
		if roomGone {
			eventType = "room_deleted"
		}
		client.enqueueEvent(watchRoomServerEvent{Type: eventType, RoomID: client.roomID})
		client.close()
		return false
	}

	if !app.watchRoomCredentialCurrent(r, client.user.ID, client.auth) {
		client.close()
		return false
	}
	return true
}

// A logout destroys the cookie session without changing the version, so check both.
func (app *Application) watchRoomCredentialCurrent(r *http.Request, userID int64, auth watchRoomClientAuth) bool {
	if auth.deviceID != 0 {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		device, err := app.Queries.GetDeviceByTokenHash(r.Context(), hashDeviceToken(token))
		return err == nil && device.ID == auth.deviceID
	}

	if auth.sessionToken == "" {
		return false
	}
	_, found, err := app.SessionManager.Store.Find(auth.sessionToken)
	if err != nil || !found {
		return false
	}

	current, err := app.currentSessionVersion(r.Context(), userID)
	return err == nil && current == auth.sessionVersion
}
